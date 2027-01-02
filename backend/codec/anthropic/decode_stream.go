package anthropic

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

type streamDecoder struct {
	// stopped 记录是否已见 message_stop，避免 Finish 重复补发。
	stopped bool
	// irHalted / errEmitted 实现 EvError 外部输出锁：一旦发出 EvError，
	// Feed 与 Finish 后续返回恒为 nil，不补闭合块或 message_stop。
	irHalted   bool
	errEmitted bool
	// sawBusinessStop 记录是否见过非空 stop_reason 的 message_delta 或 message_stop。
	sawBusinessStop bool
	sawToolUse      bool
	sawStopReason   bool
	// clientToolNameOK / clientToolArgs 记录客户端 tool_use 块补兜底名之前的
	// 原名非空标记与累计入参原文，供 end_turn 升格判据与非流式对齐（仅客户端
	// tool_use 入表，server_tool_use 不入表）。
	clientToolNameOK map[int]bool
	clientToolArgs   map[int]string
	sentDelta        bool
	stopReason       ir.StopReason
	usage            *ir.Usage
	terminalUsage    *ir.Usage
	deltaPromptMask  uint8
	terminal         ir.TerminalInfo
	// contextManagement 暂存 message_delta 帧顶层的上下文编辑回执（官方
	// BetaRawMessageDeltaEvent.context_management）：回执随终止帧抵达，但进度帧
	// 也可能先带，先收下、合并进终止 EvMessageDelta 统一交付，避免早退分支丢掉。
	contextManagement json.RawMessage
	// notes 记录改写说明，走响应侧诊断通道。
	notes []string
	// droppedUnknown 不认识的事件型/delta 型计数：静默丢弃会让官方新增的
	// 事件型（或代理上游乱发的类型）完全不可见，经 Notes() 报出。
	droppedUnknown int
	// droppedCompaction 服务端压缩回执帧计数：官方类型、语义清楚，但
	// encrypted_content 要求下一轮逐字回传而 IR 没有槽位。与 droppedUnknown
	// 分账——混进去会把「认识但装不下」误报成「不认识」。
	droppedCompaction int
	// inferenceSpeedDrop 记上游完整 Usage 回显的推理速度档位（usage.speed，
	// "standard"/"fast"）：IR 无槽位，探测真载荷（非空串）后经 Notes() 报出
	// （InferenceSpeedDropNote）。speed 是响应级回执、只随完整 Usage 抵达
	// （message_start 与非流式），按响应级跨帧去重记首次非空档位（空串=未见过）。
	inferenceSpeedDrop string
	// estimatedThinkingTokens 累加 thinking_delta 帧的思考 token 进度估算增量
	// （estimated_tokens，thinking-token-count-2026-05-13 beta）：IR 无槽位，探测
	// 真载荷（可解析整数增量）累加后经 Notes() 报出（EstimatedThinkingTokensDropNote）。
	// 它是流式逐帧进度 hint（display=omitted 时客户端唯一的思考进度信号），按响应级
	// 聚合成单一总量、整流只报一次（同 usage 聚合口径，天然跨帧去重）；空壳增量贡献 0。
	estimatedThinkingTokens int64
	// droppedBadFrames 外层 JSON 都解不开的坏帧计数：结构损坏而非内容损坏，
	// 跳过续流（SSE 以事件边界自同步，坏一帧不污染后续帧），经 Notes() 报出。
	// 与 droppedUnknown 分账——那是「认识帧但类型不认识」，这是「帧根本解不开」。
	droppedBadFrames int
	// wireToIR 把当前开着的上游 content_block 索引映射到唯一 IR 块索引：
	// 非规范代理会在 content_block_stop 后复用 index（每块都发 index:0），
	// 直接透传 ev.Index 会让后一块覆盖前一块。nextIR 单调递增保证同一线索
	// 索引先后承载多个块时 IR 索引互不冲突；正常递增流映射后索引不变。
	wireToIR   map[int]int
	nextIR     int
	closedWire map[int]bool
	// msgID / toolSeq 用于流式 tool_use 缺 id 时合成可配对且不冲突的工具 ID。
	msgID   string
	toolSeq int
}

func newStreamDecoder() *streamDecoder { return &streamDecoder{} }

// lookupIRIndex 查当前 wire 索引对应的 IR 索引；未见过开块帧（如非规范上游直发
// delta）时回退原索引，保持既有直发兼容行为。
func (d *streamDecoder) lookupIRIndex(wire int) int {
	if irIdx, ok := d.wireToIR[wire]; ok {
		return irIdx
	}
	return wire
}

// Notes 实现 codec.StreamNotes。未知帧计数在读取后排干：数字要的是整流结论，
// 重复调用不该把同一批帧再报一遍。
func (d *streamDecoder) Notes() []string {
	notes := d.notes
	if d.droppedUnknown > 0 {
		notes = append(notes, fmt.Sprintf(
			"ignored %d stream event(s) or delta(s) of a type this decoder does not know: the wire carried types outside the documented set, their payload was dropped because no mapping exists", d.droppedUnknown))
		d.droppedUnknown = 0
	}
	if d.droppedCompaction > 0 {
		notes = append(notes, fmt.Sprintf(
			"dropped %d compaction delta(s): the upstream's server-side context compaction receipt must be round-tripped verbatim on the next turn, but no protocol slot carries it through the relay", d.droppedCompaction))
		d.droppedCompaction = 0
	}
	if d.inferenceSpeedDrop != "" {
		notes = append(notes, codec.InferenceSpeedDropNote(d.inferenceSpeedDrop))
		d.inferenceSpeedDrop = ""
	}
	if d.estimatedThinkingTokens > 0 {
		notes = append(notes, codec.EstimatedThinkingTokensDropNote(d.estimatedThinkingTokens))
		d.estimatedThinkingTokens = 0
	}
	if d.droppedBadFrames > 0 {
		notes = append(notes, codec.BadFrameSkipNote(d.droppedBadFrames))
		d.droppedBadFrames = 0
	}
	return codec.DedupeNotes(notes)
}

func (d *streamDecoder) Feed(event, data string) ([]ir.Event, error) {
	// message_stop 即终态：上游多送的迟到 delta、ping 或 error 一律吞掉，
	// 避免终态后客户端再收正文污染聚合或收到正常结束后的 error 帧。
	if d.irHalted || d.stopped {
		return nil, nil
	}
	out, split, err := codec.FeedWithSplit(event, data, d.feedOne)
	if split {
		d.notes = append(d.notes, codec.MultipleJSONDocsNote)
	}
	// 整行解不开也拆不出多文档：结构上可忽略的坏帧，计数后吞成无事件无错误，
	// 读流循环据此续流而不是终止整流。内容损坏帧不包裹 ErrSkipFrame，照常上抛。
	if errors.Is(err, codec.ErrSkipFrame) {
		d.droppedBadFrames++
		return nil, nil
	}
	return out, err
}

// isPlaceholderInput 判断开启帧上的 input 是否不含信息。
func isPlaceholderInput(input string) bool {
	switch strings.TrimSpace(input) {
	case "", "null", "{}":
		return true
	default:
		return false
	}
}

func (d *streamDecoder) feedOne(event, data string) ([]ir.Event, error) {
	// ping 帧的 data 可能是空对象，解析它没有意义。
	if event == evPing {
		return []ir.Event{{Type: ir.EvPing}}, nil
	}
	if strings.TrimSpace(data) == "" {
		return nil, nil
	}

	var ev streamEvent
	if err := json.Unmarshal([]byte(data), &ev); err != nil {
		if (event == evError || ev.Type == evError) && json.Valid([]byte(data)) {
			if norm, ok := codec.NormalizeStreamErrorJSON([]byte(data), nil, []string{"message", "type"}, true); ok {
				var ev2 streamEvent
				if json.Unmarshal(norm, &ev2) == nil && ev2.Error != nil {
					// 与非流式 DecodeError 同源：字段类型错误不丢 type/message，走既有错误出口。
					return d.emitErrorOnce(codec.WithRetryAfter(convertError(0, ev2.Error), nil)), nil
				}
			}
		}
		// 帧外层解不开：交 ClassifyBadFrame 按「有没有完整文档已解出来」分类——
		// 纯垃圾帧包裹 ErrSkipFrame（Feed 计数跳过续流），残缺多文档行返回内容
		// 损坏错误（fail-fast，除非 FeedWithSplit 能干净拆开）。
		return nil, codec.ClassifyBadFrame(err, data)
	}
	// event 行缺失或写的是 SSE 规范默认类型 message（二者在 SSE 规范里等价）时，
	// 以 data 内的 type 为准；本协议事件类型集合不含字面 "message"。
	kind := event
	if kind == "" || kind == "message" {
		kind = ev.Type
	}

	switch kind {
	case evMessageStart:
		out := ir.Event{Type: ir.EvMessageStart}
		if ev.Message != nil {
			d.msgID = ev.Message.ID
			out.MessageID = ev.Message.ID
			out.Model = ev.Message.Model
			// 上游回显的实际执行档位原值进 IR，跨族映射在出站编码做。
			// 官方把 service_tier 放在 message_start 的 usage 下，不是 message 顶层。
			out.ServiceTier = ev.Message.Usage.ServiceTier
			out.Container = decodeContainer(ev.Message.Container)
			// 诊断回执随 message_start 的完整 Message 抵达（官方 Delta 无此字段），
			// 原文透传进 IR，同族回写、跨族由有损诊断报出。
			out.AnthropicDiagnostics = normalizeRawReceipt(ev.Message.Diagnostics)
			// 推理速度档位回显（usage.speed）：IR 无槽位，探测真载荷（非空串）
			// 按响应级跨帧去重记首次档位，经 Notes() 报出（InferenceSpeedDropNote）。
			if mode := inferenceSpeedPayload(ev.Message.Usage.Speed); mode != "" && d.inferenceSpeedDrop == "" {
				d.inferenceSpeedDrop = mode
			}
			u := convertUsage(ev.Message.Usage)
			out.Usage = &u
			tu := u
			d.terminalUsage = &tu
			d.terminal.Usage = d.terminalUsage
		}
		return []ir.Event{out}, nil

	case evContentBlockStart:
		block := ir.Block{Type: ir.BlockText}
		if len(ev.BlockRaw) > 0 {
			b, ok, err := decodeRawBlock(ev.BlockRaw)
			if err != nil {
				return nil, ir.NewError(ir.ErrUpstream, 0, "",
					fmt.Sprintf("undecodable content block: %v", err))
			}
			if !ok {
				return nil, nil
			}
			// redacted_thinking 不再丢弃：同族（anthropic 客户端）要逐字收到它，
			// 才能在下一轮原样回传，Anthropic 的续话校验才不会断链。跨族客户端
			// 表达不了，由各自的出站编码器跳过并报有损。涂抹块没有 delta，密文随
			// 块开始全量下发（与 web_search_tool_result.content 同一处置）。
			// 未知块型同理留成不透明块，随块开始全量下发，同族逐字回吐。
			block = b
			// 块开启时的 input 通常是占位空对象，真正入参由后续 input_json_delta
			// 累积；留着占位符会被当成前缀拼进入参，产出非法 JSON。
			if block.ToolUse != nil && isPlaceholderInput(block.ToolUse.Input) {
				block.ToolUse.Input = ""
			}
			// server_tool_use 同款：查询串同样经 input_json_delta 续传。
			if block.ServerToolUse != nil && isPlaceholderInput(block.ServerToolUse.Input) {
				block.ServerToolUse.Input = ""
			}
		}
		origToolNameOK := block.ToolUse != nil && block.ToolUse.Name != ""
		if block.ToolUse != nil {
			d.sawToolUse = true
			// 非规范上游可能漏发 tool_use 的 name/id：响应解码侧补兜底名与合成 ID，
			// 避免同族吐出空 id/name 导致官方 SDK 校验失败或 tool_result 配对冲突。
			// 不动请求共用的 decodeRawBlock；此处仅改响应流副本的字段值。
			if block.ToolUse.Name == "" {
				block.ToolUse.Name = "unknown_tool"
			}
			if block.ToolUse.ID == "" {
				d.toolSeq++
				block.ToolUse.ID = codec.SynthToolID(d.msgID, block.ToolUse.Name, d.toolSeq)
			}
		}
		// content_block_start 偶尔自带非空初始 text / thinking（部分实现与代理
		// 合并首帧）。IR 约定正文与思考只走增量事件：骨架必须清空这两个字段、
		// 把初始内容补发为紧随 EvBlockStart 的增量帧。否则跨族编码器
		// （chat/gemini/responses 只认增量、忽略开块骨架正文）会静默丢掉首段内容，
		// 同族聚合器若同时读骨架与增量还会重复计数。
		var initText, initThinking string
		if block.Type == ir.BlockText && block.Opaque == nil && block.Text != "" {
			initText = block.Text
			block.Text = ""
		}
		if block.Type == ir.BlockThinking && block.Thinking != nil &&
			!block.Thinking.Redacted && block.Thinking.Text != "" {
			initThinking = block.Thinking.Text
			block.Thinking.Text = ""
		}
		if d.wireToIR == nil {
			d.wireToIR = map[int]int{}
		}
		irIdx := d.nextIR
		d.nextIR++
		if block.ToolUse != nil {
			if d.clientToolNameOK == nil {
				d.clientToolNameOK = map[int]bool{}
				d.clientToolArgs = map[int]string{}
			}
			d.clientToolNameOK[irIdx] = origToolNameOK
			d.clientToolArgs[irIdx] = block.ToolUse.Input
		}
		d.wireToIR[ev.Index] = irIdx
		delete(d.closedWire, ev.Index)
		out := []ir.Event{{Type: ir.EvBlockStart, Index: irIdx, Block: &block}}
		if initText != "" {
			out = append(out, ir.Event{Type: ir.EvTextDelta, Index: irIdx, Text: initText})
		}
		if initThinking != "" {
			out = append(out, ir.Event{Type: ir.EvThinkingDelta, Index: irIdx, Text: initThinking})
		}
		// 有实现在开启帧就给出完整入参且不再发增量。IR 约定入参只走增量事件，
		// 所以补发一帧：留在块里会被下游编码器按「开启帧入参必为空」丢掉。
		if block.ToolUse != nil && block.ToolUse.Input != "" {
			input := block.ToolUse.Input
			block.ToolUse.Input = ""
			out = append(out, ir.Event{Type: ir.EvToolInput, Index: irIdx, Text: input})
		}
		if block.ServerToolUse != nil && block.ServerToolUse.Input != "" {
			input := block.ServerToolUse.Input
			block.ServerToolUse.Input = ""
			out = append(out, ir.Event{Type: ir.EvToolInput, Index: irIdx, Text: input})
		}
		return out, nil

	case evContentBlockDelta:
		if ev.Delta == nil || d.closedWire[ev.Index] {
			return nil, nil
		}
		irIdx := d.lookupIRIndex(ev.Index)
		switch ev.Delta.Type {
		case deltaText:
			return []ir.Event{{Type: ir.EvTextDelta, Index: irIdx, Text: ev.Delta.Text}}, nil
		case deltaInputJSON:
			// R9-11 官方常在 tool_use 开块后先发一条 partial_json:"" 的空增量；
			// 空文本事件不发，避免下游误判已收到参数而跳过 "{}" 兜底或误报 IncompleteTools。
			if ev.Delta.PartialJSON == "" {
				return nil, nil
			}
			if _, tracked := d.clientToolArgs[irIdx]; tracked {
				d.clientToolArgs[irIdx] += ev.Delta.PartialJSON
			}
			return []ir.Event{{Type: ir.EvToolInput, Index: irIdx, Text: ev.Delta.PartialJSON}}, nil
		case deltaThinking:
			// 思考 token 进度估算增量（estimated_tokens）：IR 无槽位，累加真载荷
			// （可解析整数增量）经 Notes() 报出（EstimatedThinkingTokensDropNote）。
			// null/缺省/非整数空壳贡献 0（规则 a），不影响思考正文增量交付。
			d.estimatedThinkingTokens += estimatedTokensPayload(ev.Delta.EstimatedTokens)
			return []ir.Event{{Type: ir.EvThinkingDelta, Index: irIdx, Text: ev.Delta.Thinking}}, nil
		case deltaSignature:
			return []ir.Event{{
				Type:          ir.EvSigDelta,
				Index:         irIdx,
				Text:          ev.Delta.Signature,
				SignatureFrom: Name,
			}}, nil
		case deltaCitations:
			// 每帧只带一条引用，原文收进 RawMessage：官方五种形态字段互不相同，
			// 逐字段建模会在这一步就把文档类引用的定位字段丢掉。citation 键
			// 缺失或为 null（畸形上游）时 citationsToIR 会跳过非对象元素，
			// 这里再判空避免发一条零事件。
			cs := citationsToIR([]json.RawMessage{ev.Delta.Citation})
			if len(cs) == 0 {
				return nil, nil
			}
			return []ir.Event{{Type: ir.EvCitation, Index: irIdx, Citations: cs}}, nil
		case deltaCompaction:
			// 服务端压缩回执：encrypted_content 官方要求下一轮逐字回传，
			// IR 没有槽位。这是「认识但装不下」，与「连语义都不认识的型」
			// 分账计数，两条注记各报各的。
			d.droppedCompaction++
			return nil, nil
		default:
			// 未知 delta 类型：跳过而非报错，上游新增字段不该让整个流失败。
			// 但计数经 Notes() 报出——静默丢弃会让新 delta 型完全不可见。
			d.droppedUnknown++
			return nil, nil
		}

	case evContentBlockStop:
		if d.closedWire[ev.Index] {
			return nil, nil
		}
		irIdx := d.lookupIRIndex(ev.Index)
		delete(d.wireToIR, ev.Index)
		if d.closedWire == nil {
			d.closedWire = map[int]bool{}
		}
		d.closedWire[ev.Index] = true
		return []ir.Event{{Type: ir.EvBlockStop, Index: irIdx}}, nil

	case evMessageDelta:
		if ev.Usage != nil {
			// 官方 MessageDeltaUsage 无 speed，但 delta 帧按完整 wireUsage 宽松读：
			// 非规范上游若在 delta 带 speed 同样探测，与 message_start 同判据去重。
			if mode := inferenceSpeedPayload(ev.Usage.Speed); mode != "" && d.inferenceSpeedDrop == "" {
				d.inferenceSpeedDrop = mode
			}
			u := convertUsage(*ev.Usage)
			mask, hasOut := deltaPromptPresence(data)
			if d.usage == nil {
				d.usage = &u
			} else {
				ir.MergeUsage(d.usage, u)
			}
			// MergeUsage 只在非零时覆盖 OutputTokens：delta 显式上报 output_tokens（含 0）
			// 是上游累计值表态，与下方 d.terminalUsage 的 hasOut 分支同口径直接覆盖，
			// 否则终止帧 EvMessageDelta.Usage（d.usage）会残留中段进度值。
			if hasOut {
				d.usage.OutputTokens = u.OutputTokens
			}
			applyDeltaPromptOverwrite(d.usage, u, mask)
			if d.terminalUsage == nil {
				tu := u
				d.terminalUsage = &tu
			} else {
				ir.MergeUsage(d.terminalUsage, u)
				if hasOut {
					d.terminalUsage.OutputTokens = u.OutputTokens
				}
			}
			applyDeltaPromptOverwrite(d.terminalUsage, u, mask)
			d.deltaPromptMask |= mask
			d.terminal.Usage = d.terminalUsage
		}
		// 上下文编辑回执在 message_delta 帧顶层（不在 delta 内）：先收下，
		// 进度帧早退也不丢，合并进终止 EvMessageDelta 统一交付。显式 null 归一为没给。
		if len(ev.ContextManagement) > 0 && string(ev.ContextManagement) != "null" {
			d.contextManagement = ev.ContextManagement
		}
		// 官方聚合器对 message_delta 的 stop_reason 是直接覆盖赋值：中段
		// stop_reason:null 的进度帧会把已确认的 stop_reason 洗回 None。
		// 因此只把携带非空 stop_reason 的终止帧作为 EvMessageDelta 交出，
		// 中段 usage 帧只更新内部缓存，合并进终止帧统一交付。
		if ev.Delta == nil || ev.Delta.StopReason == "" || d.sawStopReason {
			return nil, nil
		}
		if n := stopReasonDecodeNote(ev.Delta.StopReason); n != "" {
			d.notes = append(d.notes, n)
		}
		out := ir.Event{Type: ir.EvMessageDelta}
		out.StopReason = convertStopReason(ev.Delta.StopReason)
		// 与非流式 DecodeResponseLossy 同源：上游中转给 end_turn 却带完整客户端
		// tool_use 块时升格 tool_use，避免客户端看到 finish_reason=stop 配
		// tool_calls（或 tool_use 块配 end_turn）而不执行工具。
		if out.StopReason == ir.StopEndTurn && d.hasCompleteClientTool() {
			out.StopReason = ir.StopToolUse
		}
		out.StopSequence = adoptStopSequence(out.StopReason, ev.Delta.StopSequence)
		out.Container = decodeContainer(ev.Delta.Container)
		out.StopDetails = decodeStopDetails(ev.Delta.StopDetails)
		out.AnthropicContextManagement = d.contextManagement
		out.Usage = d.usage
		out.DeltaPromptUsageMask = d.deltaPromptMask
		d.sawBusinessStop = true
		d.sawStopReason = true
		d.sentDelta = true
		d.stopReason = out.StopReason
		d.terminal.SawTerminalSignal = true
		d.terminal.StopReason = out.StopReason
		d.terminal.State = ir.TerminalStateForStopReason(out.StopReason)
		return []ir.Event{out}, nil

	case evMessageStop:
		var out []ir.Event
		// 部分兼容上游省略 message_delta（或 delta.stop_reason 为空）就直接发
		// message_stop：不能把空 stopReason 交给下游默认成 end_turn/stop，把工具
		// 调用谎报为普通结束。有完整客户端工具块时推断 tool_use，否则 end_turn，
		// 并在 message_stop 前补发带用量的 EvMessageDelta 供各出站编码器收尾。
		if !d.sawStopReason {
			sr := ir.StopEndTurn
			// 升格判据与 message_delta 路径（hasCompleteClientTool）及非流式
			// DecodeResponseLossy 同源（R8-12）：只认原名非空、入参合法 JSON 的
			// 完整客户端工具块。半截/非法入参或缺名的 tool_use 块不算完整调用，
			// 不能据此把停因抬成 tool_use——否则下游 chat 出站给 finish_reason=
			// tool_calls 配一段截断的非法 JSON 入参，客户端照单执行即报错。
			if d.hasCompleteClientTool() {
				sr = ir.StopToolUse
			}
			d.stopReason = sr
			d.sawStopReason = true
			d.sentDelta = true
			out = append(out, ir.Event{Type: ir.EvMessageDelta, StopReason: sr, Usage: d.usage, DeltaPromptUsageMask: d.deltaPromptMask})
			d.notes = append(d.notes,
				"filled in stop_reason before message_stop: upstream omitted message_delta stop_reason; inferred "+string(sr))
		}
		d.stopped = true
		d.sawBusinessStop = true
		d.terminal.SawTerminalSignal = true
		if d.terminal.State == "" || d.terminal.State == ir.TerminalInProgress {
			d.terminal.State = ir.TerminalStateForStopReason(d.stopReason)
		}
		d.terminal.StopReason = d.stopReason
		if d.terminalUsage != nil {
			d.terminal.Usage = d.terminalUsage
		}
		out = append(out, ir.Event{Type: ir.EvMessageStop})
		return out, nil

	case evError:
		return d.emitErrorOnce(codec.WithRetryAfter(convertError(0, ev.Error), nil)), nil

	default:
		// 未知事件型：跳过而非报错（上游新增事件不该让整个流失败），
		// 但计数经 Notes() 报出，静默丢弃会让新事件型完全不可见。
		d.droppedUnknown++
		return nil, nil
	}
}

// Finish 按终止契约收尾：已确认业务终止只补齐缺失的 message_stop；
// 未达业务终止即 EOF 判 PrematureEOF，只发一次 EvError，绝不伪造 end_turn。
func (d *streamDecoder) Finish() []ir.Event {
	if d.irHalted || d.stopped {
		return nil
	}
	d.stopped = true
	if d.sawBusinessStop {
		d.terminal.State = ir.TerminalStateForStopReason(d.stopReason)
		d.terminal.StopReason = d.stopReason
		if d.terminalUsage != nil {
			d.terminal.Usage = d.terminalUsage
		}
		var out []ir.Event
		if d.sawStopReason && !d.sentDelta {
			out = append(out, ir.Event{Type: ir.EvMessageDelta, StopReason: d.stopReason, Usage: d.usage, DeltaPromptUsageMask: d.deltaPromptMask})
		}
		out = append(out, ir.Event{Type: ir.EvMessageStop})
		d.notes = append(d.notes,
			"upstream stream ended after stop_reason without message_stop; completed business termination with terminal stop_reason preserved")
		return out
	}
	d.terminal.State = ir.TerminalPrematureEOF
	return d.emitErrorOnce(codec.PrematureEOFError())
}

func (d *streamDecoder) emitErrorOnce(e *ir.Error) []ir.Event {
	if d.errEmitted {
		return nil
	}
	d.errEmitted = true
	d.irHalted = true
	d.terminal.SawErrorEvent = true
	if d.terminal.State == "" || d.terminal.State == ir.TerminalInProgress {
		if e != nil && e.Kind == ir.ErrCanceled {
			d.terminal.State = ir.TerminalCanceled
		} else {
			d.terminal.State = ir.TerminalFailed
		}
	}
	if e != nil {
		d.terminal.ErrorKind = e.Kind
		d.terminal.ErrorCode = e.Code
	}
	return []ir.Event{{Type: ir.EvError, Err: e}}
}

// TerminalInfo 实现 codec.StreamTerminalInfo 可选接口。
func (d *streamDecoder) TerminalInfo() ir.TerminalInfo {
	if d.terminal.Usage == nil && d.terminalUsage != nil {
		d.terminal.Usage = d.terminalUsage
	}
	if d.terminal.Usage == nil && d.usage != nil {
		d.terminal.Usage = d.usage
	}
	return d.terminal.Clone()
}

// deltaPromptPresence 读取 message_delta.usage 中非 null 的提示侧计数键与
// output_tokens 是否出现，与官方 SDK「非 None 即覆盖」的判据一致。
func deltaPromptPresence(data string) (mask uint8, hasOut bool) {
	var top struct {
		Usage map[string]json.RawMessage `json:"usage"`
	}
	if err := json.Unmarshal([]byte(data), &top); err != nil || top.Usage == nil {
		return 0, false
	}
	present := func(k string) bool {
		raw, ok := top.Usage[k]
		return ok && string(raw) != "null"
	}
	if present("input_tokens") {
		mask |= ir.PromptDeltaInputTokens
	}
	if present("cache_read_input_tokens") {
		mask |= ir.PromptDeltaCacheRead
	}
	if present("cache_creation_input_tokens") {
		mask |= ir.PromptDeltaCacheWrite
	}
	hasOut = present("output_tokens")
	if hasOut {
		mask |= ir.PromptDeltaOutputTokens
	}
	return mask, hasOut
}

func applyDeltaPromptOverwrite(dst *ir.Usage, src ir.Usage, mask uint8) {
	if dst == nil {
		return
	}
	if mask&ir.PromptDeltaInputTokens != 0 {
		dst.InputTokens = src.InputTokens
	}
	if mask&ir.PromptDeltaCacheRead != 0 {
		dst.CacheReadTokens = src.CacheReadTokens
	}
	if mask&ir.PromptDeltaCacheWrite != 0 {
		dst.CacheWriteTokens = src.CacheWriteTokens
	}
}

// DecodeResponse 解非流式响应。数据面对上游一律流式，
// 这个路径只在 count_tokens 之类的非流式接口用到。
func DecodeResponse(body []byte) (*ir.Response, error) {
	resp, _, err := DecodeResponseLossy(body)
	return resp, err
}

// DecodeResponseLossy 与流式路径对齐：除响应外回报非标准 stop_reason 注记，
// 并在上游把带完整 tool_use 的消息误标 end_turn / 空停因时把停因抬升为 tool_use。
func DecodeResponseLossy(body []byte) (*ir.Response, []string, error) {
	var w wireResponse
	if err := json.Unmarshal(body, &w); err != nil {
		return nil, nil, ir.NewError(ir.ErrUpstream, 0, "",
			fmt.Sprintf("undecodable response: %v", err))
	}
	// 错误信封守卫（Chat/Gemini 非流式已有同款）：部分中转会把 type:"error"
	// 或带非空 error 对象的失败信封以 HTTP 200 发来，不能伪造成空 end_turn。
	var head struct {
		Type  string     `json:"type"`
		Error *wireError `json:"error"`
	}
	_ = json.Unmarshal(body, &head)
	if head.Type == "error" || (head.Error != nil && (head.Error.Type != "" || head.Error.Message != "")) {
		return nil, nil, DecodeError(0, nil, body)
	}
	out := &ir.Response{
		ID:          w.ID,
		Model:       w.Model,
		StopReason:  convertStopReason(w.StopReason),
		StopDetails: decodeStopDetails(w.StopDetails),
		Usage:       convertUsage(w.Usage),
		// 官方 service_tier 在 usage 下，不是 Message 顶层。
		ServiceTier: w.Usage.ServiceTier,
		Container:   decodeContainer(w.Container),
	}
	out.StopSequence = adoptStopSequence(out.StopReason, w.StopSequence)
	// 请求级诊断回执（Message.diagnostics={cache_miss_reason}）原文透传：客户端
	// 在请求侧用 diagnostics.previous_message_id 索要（ir.Request.Diagnostics），
	// 上游在此回填缓存失配归因。显式 null（未索要或后台比对未完成）归一为没给，
	// 同族 anthropic→anthropic 逐字回写，跨族无槽位由有损诊断报出。
	out.AnthropicDiagnostics = normalizeRawReceipt(w.Diagnostics)
	// 上下文编辑回执（beta Message.context_management={applied_edits}）原文透传：
	// 客户端在请求侧用 context_management.edits 索要裁剪，上游在此回填实际施加的
	// 编辑明细。显式 null 归一为没给，同族逐字回写，跨族无槽位由有损诊断报出。
	out.AnthropicContextManagement = normalizeRawReceipt(w.ContextManagement)
	blocks, err := decodeBlocks(w.Content)
	if err != nil {
		return nil, nil, ir.NewError(ir.ErrUpstream, 0, "",
			fmt.Sprintf("undecodable response block: %v", err))
	}
	out.Content = blocks
	// 非流式上游 tool_use 缺 id 时合成配对 ID（只改响应路径，不动与请求共用的
	// decodeBlocks），否则跨族编码到强制非空 id 的协议会被官方 SDK 拒收。
	synthSeq := 0
	for i := range out.Content {
		b := &out.Content[i]
		if b.Type == ir.BlockToolUse && b.ToolUse != nil && b.ToolUse.ID == "" {
			synthSeq++
			b.ToolUse.ID = codec.SynthToolID(out.ID, b.ToolUse.Name, synthSeq)
		}
	}
	// 上游中转有时带完整工具调用却回 end_turn 或缺省停因：若原样下发，
	// OpenAI 客户端会看到 finish_reason=stop 配 tool_calls（或 Anthropic 客户端
	// 收到 tool_use 却非 tool_use 停因），触发「不收尾/等下一轮」异常。
	if out.StopReason == ir.StopEndTurn || out.StopReason == "" {
		for i := range out.Content {
			b := &out.Content[i]
			if b.Type == ir.BlockToolUse && b.ToolUse != nil && b.ToolUse.Name != "" &&
				(b.ToolUse.Input == "" || json.Valid([]byte(b.ToolUse.Input))) {
				out.StopReason = ir.StopToolUse
				break
			}
		}
	}
	// 补名放在停因升格之后：升格判据只看上游原本给出非空 name 的块，
	// 避免把 name:"" 配 end_turn 的上游异常组合改写成 tool_use 停因。
	for i := range out.Content {
		b := &out.Content[i]
		if b.Type == ir.BlockToolUse && b.ToolUse != nil && b.ToolUse.Name == "" {
			b.ToolUse.Name = "unknown_tool"
		}
	}
	var notes []string
	if n := stopReasonDecodeNote(w.StopReason); n != "" {
		notes = append(notes, n)
	}
	// 推理速度档位回显（usage.speed）：IR 无槽位，探测真载荷（非空串）报出，
	// 与流式 message_start/message_delta 同判据（规则 b）。空壳不计（规则 a）。
	if mode := inferenceSpeedPayload(w.Usage.Speed); mode != "" {
		notes = append(notes, codec.InferenceSpeedDropNote(mode))
	}
	return out, notes, nil
}

// DecodeError 把上游错误响应归一成 ir.Error。
func DecodeError(status int, header http.Header, body []byte) *ir.Error {
	var env wireErrorEnvelope
	// 字段类型不匹配不算「什么都没解到」：外层 body 已是合法 JSON，Go 的
	// 解码器记下类型错误后仍会解完其余键——message 写成数字时，解得好的
	// type 不能跟着一起丢，归因靠的是它。
	_ = json.Unmarshal(body, &env)
	if env.Error.Message != "" {
		return codec.WithRetryAfter(codec.WithParam(convertError(status, &env.Error), body), header)
	}
	if env.Error.Type != "" {
		return codec.WithRetryAfter(codec.WithParam(
			codec.SalvagedError(status, body, env.Error.Type), body), header)
	}
	// 上游没按本协议的错误结构回（网关 HTML、兼容层自创字段名之类）：
	// 尽力从任意形状里挖消息，挖不到才回落状态码描述。
	return codec.WithRetryAfter(codec.WithParam(codec.FallbackError(status, body), body), header)
}

func convertError(status int, e *wireError) *ir.Error {
	if e == nil {
		return ir.NewError(codec.KindForStatus(status, ""), status, "", "upstream error without detail")
	}
	// 消息位上可能是被字符串化的下游错误体，取出里面的真消息再归类：
	// 上下文超限的判定要看消息文本，读到一串转义引号就判不出来了。
	msg := codec.RefineMessage(e.Message)
	kind := codec.KindFor(status, e.Type, msg)
	err := ir.NewError(kind, status, e.Type, msg)
	if status == 0 {
		// 流内 error 帧不带 HTTP 状态：按官方文档为错误码补回对应 HTTP 码，
		// 避免回落 StatusForKind 后丢失 529/413/403/409 语义。
		switch strings.ToLower(strings.TrimSpace(e.Type)) {
		case "overloaded_error":
			// Anthropic 的过载专属码是 529，不补则按 500 呈现，SDK 不会按 OverloadedError 分类。
			err.StatusCode = 529 // 529 Overloaded（非 RFC 标准码，net/http 无常量）
		case "request_too_large":
			err.StatusCode = 413
		case "permission_error":
			err.StatusCode = 403
		case "conflict_error":
			err.StatusCode = 409
		}
	}
	return err
}

// inferenceSpeedPayload 判定 usage.speed 是否带了真载荷：返回非空档位串才算
// （"standard"/"fast" 等）。null/缺省/空串/非字符串（数字/布尔/对象/数组）一律
// 归空串空壳（规则 a），不计丢弃。用 RawMessage 收 Probe 槽，畸形值不新增拒绝
// 路径：json.Unmarshal 进 string 失败即空壳，绝不因 speed 类型不符让整份 usage
// 解析失败。流式与非流式共用本判据（规则 b）。
func inferenceSpeedPayload(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return ""
	}
	return s
}

// estimatedTokensPayload 判定 thinking_delta 的 estimated_tokens 是否带了真载荷：
// 返回可解析的整数增量（官方 beta Optional[int]，非负）。null/缺省/非整数（字符串/
// 布尔/对象/数组/浮点）一律归 0 空壳（规则 a），不计丢弃。用 RawMessage 收 Probe 槽，
// 畸形值不新增拒绝路径：json.Unmarshal 进 int64 失败即空壳，绝不因 estimated_tokens
// 类型不符让整帧 thinking_delta 解析失败。estimated_tokens 仅流式 thinking_delta 帧
// 携带（非流式响应无此键），故只流式解码器累加本判据；措辞由独立构造器统一（规则 b）。
func estimatedTokensPayload(raw json.RawMessage) int64 {
	if len(raw) == 0 {
		return 0
	}
	var n int64
	if err := json.Unmarshal(raw, &n); err != nil {
		return 0
	}
	if n < 0 {
		return 0
	}
	return n
}

func convertUsage(u wireUsage) ir.Usage {
	out := ir.Usage{
		InputTokens:      u.InputTokens,
		OutputTokens:     u.OutputTokens,
		CacheReadTokens:  u.CacheReadInputTokens,
		CacheWriteTokens: u.CacheCreationInputTokens,
	}
	// TTL 明细：上游给了 cache_creation 对象就照实收下。明细已知时
	// 总量若缺席（上游只回细分不回合计的形态），用两档之和补齐——
	// 记账侧只认总量字段，不补就等于把这笔写入用量丢了。
	if u.CacheCreation != nil {
		out.CacheWrite5mTokens = u.CacheCreation.Ephemeral5mInputTokens
		out.CacheWrite1hTokens = u.CacheCreation.Ephemeral1hInputTokens
		out.CacheWriteDetailsKnown = true
		if out.CacheWriteTokens == 0 {
			out.CacheWriteTokens = out.CacheWrite5mTokens + out.CacheWrite1hTokens
		}
	}
	// 托管工具执行次数按次计费，收下才对得了账。
	if u.ServerToolUse != nil {
		out.WebSearchRequests = u.ServerToolUse.WebSearchRequests
		out.WebFetchRequests = u.ServerToolUse.WebFetchRequests
	}
	// 推理 token 分解（官方 usage.output_tokens_details.thinking_tokens）：
	// 已含在 output_tokens 内，单收只为成本归因。chat/responses 早就填了
	// IR.ReasoningTokens，anthropic 此前漏填→推理占比静默丢弃。message_start /
	// message_delta / 非流式响应三处都经这里解码（delta 帧按 wireUsage 宽松读）。
	if u.OutputTokensDetails != nil {
		out.ReasoningTokens = u.OutputTokensDetails.ThinkingTokens
	}
	out.InferenceGeo = u.InferenceGeo
	// beta 迭代用量细分原文透传：message_start / message_delta / 非流式响应
	// 三处都经这里解码，判别式值域在演进不建模。
	out.Iterations = u.Iterations
	applyIterationUsageTotals(&out, u.Iterations)
	return out
}

// wireUsageIteration 只读 beta usage.iterations 数组元素里计费求和需要的字段。
// 官方判别联合的 type 取值为 message / compaction / advisor_message / fallback_message；
// 未识别的 type 不进 executor 求和，仍随 Iterations 原文透传。
type wireUsageIteration struct {
	Type                     string                  `json:"type"`
	InputTokens              int64                   `json:"input_tokens"`
	OutputTokens             int64                   `json:"output_tokens"`
	CacheReadInputTokens     int64                   `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int64                   `json:"cache_creation_input_tokens"`
	CacheCreation            *wireCacheCreationUsage `json:"cache_creation"`
}

// applyIterationUsageTotals 吸收 Vercel convertAnthropicUsage / LiteLLM / Bifrost 对
// beta usage.iterations 的计费口径（R8-04）：
//
//   - 开启 compaction 时，顶层 input/output 只反映最后一轮 message 回复，不含
//     compaction 迭代的消耗；不并入则跨族客户端（收不到 iterations 明细）少算这部分 token。
//   - advisor_message 是 advisor 子模型推理，按另一模型费率单独计价，不能混进 executor 总量。
//   - 出现 fallback_message 时，顶层用量已经直接镜像真正服务的 fallback 答案，直接用顶层值，
//     不能把被拦截的主模型 message 尝试再叠一遍。
//   - 非数组/空数组/没有 executor 迭代（例如纯 advisor 回合）时保持顶层原值不动。
//
// 原始 iterations 字节始终保留在 out.Iterations，同族 beta 往返不丢明细。
func applyIterationUsageTotals(out *ir.Usage, raw json.RawMessage) {
	if out == nil || len(raw) == 0 {
		return
	}
	var iters []wireUsageIteration
	if err := json.Unmarshal(raw, &iters); err != nil || len(iters) == 0 {
		return
	}
	for i := range iters {
		if iters[i].Type == "fallback_message" {
			return
		}
	}
	var sumIn, sumOut, sumCR, sumCW, sum5m, sum1h int64
	var execCount int
	hasBreakdown := false
	for i := range iters {
		it := &iters[i]
		if it.Type != "compaction" && it.Type != "message" {
			continue
		}
		execCount++
		if it.InputTokens > 0 {
			sumIn += it.InputTokens
		}
		if it.OutputTokens > 0 {
			sumOut += it.OutputTokens
		}
		if it.CacheReadInputTokens > 0 {
			sumCR += it.CacheReadInputTokens
		}
		if it.CacheCreationInputTokens > 0 {
			sumCW += it.CacheCreationInputTokens
		}
		if it.CacheCreation != nil {
			hasBreakdown = true
			m5 := it.CacheCreation.Ephemeral5mInputTokens
			h1 := it.CacheCreation.Ephemeral1hInputTokens
			if m5 > 0 {
				sum5m += m5
			}
			if h1 > 0 {
				sum1h += h1
			}
			if it.CacheCreationInputTokens <= 0 {
				if m5 > 0 {
					sumCW += m5
				}
				if h1 > 0 {
					sumCW += h1
				}
			}
		}
	}
	if execCount == 0 {
		return
	}
	out.InputTokens = sumIn
	out.OutputTokens = sumOut
	out.CacheReadTokens = sumCR
	out.CacheWriteTokens = sumCW
	if hasBreakdown {
		// 与 LiteLLM _aggregate_cache_creation_token_details 同口径：某些迭代只给
		// 总写入量没给 TTL 拆分时，未明细分摊进默认 5m 档，保证两档之和等于总写入量。
		undetailed := sumCW - sum5m - sum1h
		if undetailed < 0 {
			undetailed = 0
		}
		out.CacheWrite5mTokens = sum5m + undetailed
		out.CacheWrite1hTokens = sum1h
		out.CacheWriteDetailsKnown = true
	}
}

// decodeStopDetails 拒绝分类进 IR。category/explanation 官方可显式 null，
// null 与缺省同归空串（官方注明二者语义相同）；RawMessage 解不进 string
// 时（上游给了非字符串）保持空串，不让类型怪异连累整个对象。
func decodeStopDetails(sd *wireStopDetails) *ir.StopDetails {
	if sd == nil {
		return nil
	}
	out := &ir.StopDetails{}
	_ = json.Unmarshal(sd.Category, &out.Category)
	_ = json.Unmarshal(sd.Explanation, &out.Explanation)
	return out
}

// normalizeRawReceipt 把上游响应侧回执原文（diagnostics / context_management 等
// RawMessage 透传字段）归一：缺席或显式 null 都视为没给（返回 nil），避免 4 字节
// 字面量被当成有效回执写回线上或触发跨族注记。非空对象（如 diagnostics 的
// {cache_miss_reason:null}——表示已索要、后台比对未完成，或 context_management 的
// {applied_edits:[...]}）原样保留，同族逐字往返。
func normalizeRawReceipt(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return raw
}

// hasCompleteClientTool 判流里是否收齐过至少一个原名非空、入参合法的客户端
// tool_use 块；判据与非流式 DecodeResponseLossy 的升格循环一致。
func (d *streamDecoder) hasCompleteClientTool() bool {
	for idx, nameOK := range d.clientToolNameOK {
		if !nameOK {
			continue
		}
		raw := d.clientToolArgs[idx]
		if raw == "" || json.Valid([]byte(raw)) {
			return true
		}
	}
	return false
}

// adoptStopSequence 只在终止原因确实是停止序列时采纳上游给的那条序列。
//
// 不无条件采纳：按这一维切分输出的客户端拿到一条未触发的序列会切错位置，
// 比拿不到更坏。上游在其他终止原因下带上这个字段（或带一个陈旧值）是
// 我们控制不了的事，能控制的是不把它传下去。
func adoptStopSequence(reason ir.StopReason, seq string) string {
	if reason != ir.StopStopSequence {
		return ""
	}
	return seq
}

func convertStopReason(s string) ir.StopReason {
	switch s {
	case "end_turn":
		return ir.StopEndTurn
	case "max_tokens":
		return ir.StopMaxTokens
	case "stop_sequence":
		return ir.StopStopSequence
	case "tool_use":
		return ir.StopToolUse
	case "refusal":
		return ir.StopContentFilter
	case "pause_turn":
		// 长时运行的服务端工具中途暂停、回合可续跑。单列而非并进 max_tokens：
		// 补救动作相反——pause_turn 要把半截回合原样续提让模型接着跑，
		// max_tokens 要抬输出配额。同族 anthropic 出站原值带回；外族出站按各自
		// 「输出不完整」档投影，并由 DescribeResponseStopReasonLoss 报折叠注记。
		return ir.StopPauseTurn
	case "model_context_window_exceeded":
		// 官方 beta 档：输入占满窗口挤断输出。兜底成 content_filter 会把
		// 截断回答伪装成被拦截，客户端的补救动作（压缩输入）与 max_tokens
		// （抬输出配额）、refusal（换问法）都不同，须单列。
		return ir.StopContextWindow
	case "compaction":
		// 上下文压缩边界：单列独立档，同族出站原值回写 compaction。
		return ir.StopCompaction
	case "schema_enforcement_failed":
		// 结构化输出 schema 强校验失败：格式生成失败而非内容安全拦截，
		// 映非安全停因（原枚举经 stopReasonDecodeNote 注记回带）。
		return ir.StopEndTurn
	case "":
		// 上游没给：留空由聚合层兜底，不能当成被拦截。
		return ""
	default:
		// 未识别的新停因不应冒充 refusal/content_filter（本协议安全拦截只有
		// refusal）：按非安全普通结束处理，并由 stopReasonDecodeNote 回带原值。
		return ir.StopEndTurn
	}
}

// stopReasonDecodeNote 为非标准/异常非安全 stop_reason（schema_enforcement_failed、
// 未识别新枚举）回带原枚举注记；正常枚举、安全 refusal 与同族原值回写的 compaction 不报。
func stopReasonDecodeNote(s string) string {
	switch s {
	case "", "end_turn", "max_tokens", "stop_sequence", "tool_use", "refusal",
		"pause_turn", "model_context_window_exceeded", "compaction":
		return ""
	default:
		return codec.FinishReasonNonSafetyNote(s)
	}
}

func renderStopReason(s ir.StopReason) string {
	switch s {
	case ir.StopEndTurn:
		return "end_turn"
	case ir.StopMaxTokens:
		return "max_tokens"
	case ir.StopStopSequence:
		return "stop_sequence"
	case ir.StopToolUse:
		return "tool_use"
	case ir.StopContentFilter:
		return "refusal"
	case ir.StopContextWindow:
		// 同族原值带回：外族上游给不出这一档，只有 anthropic 入站的
		// 往返会走到这里。
		return "model_context_window_exceeded"
	case ir.StopPauseTurn:
		// 同族原值带回：pause_turn 是 anthropic 专属档，只有 anthropic 入站
		// 的往返会走到这里；外族上游给不出，外族客户端出站由各自 render 折叠。
		return "pause_turn"
	case ir.StopCompaction:
		// 同族原值回写 compaction 边界。
		return "compaction"
	case ir.StopIncomplete:
		// 跨族投来的通用非安全未完成：本协议无免因由的 incomplete 取值，
		// 取非安全的 max_tokens（客户端至少不会把残缺结果当最终答案），
		// 成因未知由 DescribeResponseStopReasonLoss 注记报出。
		return "max_tokens"
	case ir.StopMaxMessages, ir.StopSteered:
		// responses 的消息数上限档与用户转向截断档，本协议都无对应值。取
		// max_tokens 而非 end_turn：两者都表示输出不完整，客户端至少不会把
		// 半截结果当成最终答案（end_turn 会），只是上限/成因的维度不同。
		return "max_tokens"
	default:
		return ""
	}
}
