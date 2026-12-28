package chatcompletions

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// streamDecoder 把 chat.completion.chunk 序列解成 IR 事件。
//
// 本协议没有块生命周期：正文、推理、工具入参都以「同一处隐式续写」的形式
// 出现在 delta 里。要投影进 IR 的块模型，必须在这里给每个语义槽位分配块索引，
// 并在首次出现时补发 block_start、在流结束时补发 block_stop。
type streamDecoder struct {
	started bool
	// irHalted / errEmitted 实现 EvError 外部输出锁。
	irHalted   bool
	errEmitted bool
	// sawBusinessStop 记录主候选是否已给出非空 finish_reason。
	sawBusinessStop bool
	sawDoneSentinel bool
	terminal        ir.TerminalInfo
	// slots 把语义槽位映射到块索引。键是 "text" / "reasoning"。
	// 工具调用不走这里：它要缓冲入参并延迟宣告，状态见 toolSlots。
	slots map[string]int
	// 当前仍开着的语义槽块（reasoning/refusal/text 之一）及其 IR 索引。
	// 语义槽切换时先闭合前一块再为新槽开新索引：否则 reasoning→text→reasoning
	// 会把两段思考并到文本之前，且下游 Anthropic 会在未闭合的思考块后发正文块。
	openSlotKey string
	openSlotIdx int
	hasOpenSlot bool
	closedIdx   map[int]bool
	// order 记录槽位分配顺序，用于结束时按开启顺序闭合。
	order []int
	next  int

	// toolSlots 按上游给的 index（或漏 index 重映射后的内部键）索引工具调用槽位。
	toolSlots map[int]*toolSlot
	// omittedToolKeys 把漏 index 帧在 delta.tool_calls 数组里的下标 pos 映射到
	// toolSlots 的内部键（参照 CLIProxyAPI OmittedToolCallIndexes）：漏 index 且
	// 撞数组位置时另分独立负键而不覆盖原槽，后续无 id 的无 index 续片沿它找回。
	omittedToolKeys map[int]int
	// omitSlotSeq 递减生成漏 index 重映射槽位的负键（上游真实 index 非负，不相撞）。
	omitSlotSeq int
	// byID 按调用 id 索引槽位。有些兼容实现同一次调用的分片带着不同的
	// index（每帧重新从 0 编号，或按 choice 内序号而非调用序号给），
	// 只看 index 会把一次调用拆成两个块，客户端就会重复执行同一个工具。
	// 空 id 不入索引：多个空 id 会互相误合并，把不同调用的入参串成一份非法 JSON。
	byID map[string]*toolSlot
	// callCounter 用于给没带 id 的调用合成一个。
	callCounter int
	// messageID 是上游这次响应的 id，作为合成 id 的 scope。
	// 缺它则两轮的同名调用会拿到同一个合成 id，见 codec.SynthToolID。
	messageID string
	// notes 记录改写说明，走响应侧诊断通道。
	notes []string
	// droppedCandIdx 记录见过的非零候选索引集合：按不同索引计丢掉的路数
	//（稀疏 index 如只有 0 与 3 只丢 1 路），且仍只在 Notes() 汇总一条说明。
	droppedCandIdx map[int]bool
	// serviceTier 是上游回的执行档位，随每个 chunk 顶层给出。
	serviceTier string
	// fingerprint 后端配置指纹：与档位同样的到达规律（chunk 顶层，可能
	// 晚于首帧），随首帧与收尾帧两处交付。
	fingerprint string
	// 音频输出分片（官方 ChatCompletionChunk.ChoiceDeltaAudio）：id/data/transcript
	// 逐片到达，最后一帧常只带 expires_at；攒成完整 AudioOutput 随收尾 EvMessageDelta 交付。
	audioSeen         bool
	audioID           string
	audioData         []byte
	audioExpiresAt    int64
	audioTranscript   strings.Builder
	droppedAudioParts int
	// moderation 上游的审核回执（官方 chat.completion.chunk.moderation，随独立的
	// moderation chunk 抵达，可能晚于内容帧）。攒到收尾帧交付：聚合器在
	// EvMessageDelta 上读 ev.Moderation 落进 ir.Response.ResponsesModeration。
	// chunk 无 metadata 字段（官方流式不回显 metadata），故流式只保全 moderation。
	moderation json.RawMessage
	// droppedLogprobs 携带 logprobs 载荷的 chunk 数：逐 token 概率没有 IR
	// 槽位，内容带不走，计数经 Notes() 报出，不再静默。
	droppedLogprobs int
	// synthIDs 合成了 id 的工具调用数：上游自始至终没发 id，本服务合成
	// 一个让另外三个协议能把结果回指到调用。这是改写不是透传，经 Notes()
	// 报出，客户端有权知道历史里的 id 不是上游给的原号。
	synthIDs int
	// droppedBadFrames 外层 JSON 都解不开的坏帧计数：结构损坏而非内容损坏，
	// 跳过续流（SSE 以事件边界自同步，坏一帧不污染后续帧），经 Notes() 报出。
	droppedBadFrames int
	// droppedContentParts 是 delta.content 数组里非文本 part（图片/音频/文件
	// 之类）被跳过的计数。中立的流式表示只把文本增量转发给客户端，其余种类
	// 无处安放只能丢——但丢弃不能静默。responses 的 droppedMsgParts、gemini
	// 的 droppedUnknownParts 都计数报出，本协议此前唯独漏了，经 Notes() 补齐。
	droppedContentParts int
	// droppedCitations 计「响应带了来源标注却没产出任何文本块可挂」而被整批
	// 丢弃的引用数：标注随 delta.annotations 到达，只挂到已存在的 text 槽位，
	// 没收到过正文时挂不上（硬塞会多出一个空文本块、且偏移量全失效）。这一
	// 丢弃不能静默——gemini 解码侧同损经 codec.DroppedCitationsNote 报出，本
	// 协议流式/非流式同损同报（规则 b/c），经 Notes() 补齐。
	droppedCitations int
	// pendingCitations 暂存 text 槽位尚未开启前到达的引用：部分上游会在首帧
	// role delta 或独立帧里先发 delta.annotations，正文随后才到。一旦 text
	// 槽位开启（或收尾时已有 text 槽位）即冲刷挂到该块；整流仍无 text 槽位
	// 才经 Notes() 计入 DroppedCitationsNote 报丢弃，不再把早到标注静默丢掉。
	pendingCitations []ir.Citation
	// seenCitations 记录已收下（含待冲刷）的引用指纹，去重上游逐帧全量回传
	// 的累积 annotations 列表，避免同一来源在 IR 与下游聚合结果里重复出现。
	seenCitations map[string]bool

	// stopReason 与 usage 先攒着，到 [DONE] 才发一帧 message_delta。
	// 本协议把它们分散在不同 chunk（finish_reason 一帧、usage 另一帧），
	// 各自发一帧会让下游收到两个 message_delta，Anthropic 客户端不接受。
	stopReason ir.StopReason
	usage      *ir.Usage
	// usageWire 按字段存在性合并后的上游原始 usage（prompt_tokens 含缓存口径），
	// 每次合并后重跑 convertUsage 得到 IR 口径 d.usage。
	usageWire wireUsage
	done      bool
	// finishedChoice0 在收到 choice 0 的 finish_reason 后置位：此后所有块已闭合，
	// 迟到 delta 不能再往已闭合索引发孤儿增量，重复 finish_reason 也不能覆盖停因。
	finishedChoice0 bool
	// droppedPostFinish 是 finish_reason 之后仍携带正文/思考/工具载荷而被丢弃的
	// choice 0 帧数（参考 new-api finishedChoices 处置），经 Notes() 报出不静默。
	droppedPostFinish int
	// droppedReasoningAlt 计携带未并入胜者思考异文的次要思考字段的帧数。
	droppedReasoningAlt int
}

// toolSlot 是一个正在累积的工具调用。
//
// 必须缓冲而不能边收边发：block_start 只有一次机会带上 id 与 name，
// 而各家实现给这两个字段的时机不同——有的首片就全给，有的先发几片
// arguments 才补上 name。宣告前把 arguments 攒在 pending 里，
// 等 id 与 name 都到齐再一次性放出。
// 用 Builder 而不是往字符串上 += ：分片数由上游决定，而 += 每片一次全量
// 重分配。同一条理由见 ir 聚合器的 acc。
type toolSlot struct {
	index int
	// slotKey 是该槽位在主索引 toolSlots 里的锚定键，供无 index 分片回填映射。
	slotKey int
	id      string
	name    string
	pending strings.Builder
	// raw 累积该槽位全部入参片段（不随 announce 清空），供 finishConfirmed
	// 复核参数是否完整（R8-12 Chat 收齐 tool_calls 后复核停因）。
	raw       strings.Builder
	announced bool
	// custom 标记这是 type=custom 的自定义工具调用：入参是自由文本（走 wire
	// custom.input）而非 JSON 的 function.arguments。block_start 要据此带
	// Kind=ToolCustom，聚合器才知道终态把累积的入参原文落进 InputText 并补
	// {"input":…} 投影，而不是当 JSON 参数处理。与非流式 toolUseFromCall 同口径。
	custom bool
	// sig 暂存分片里显式携带（extra_content / provider_specific_fields）的 Gemini 工具签名，
	// announce 时挂到块骨架的 ToolUse.Signature（仅签名所属的首个 call）。
	sig string
}

func newStreamDecoder() *streamDecoder {
	return &streamDecoder{
		slots:           map[string]int{},
		toolSlots:       map[int]*toolSlot{},
		omittedToolKeys: map[int]int{},
		byID:            map[string]*toolSlot{},
	}
}

func (d *streamDecoder) Feed(event, data string) ([]ir.Event, error) {
	if d.irHalted || d.done {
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

func (d *streamDecoder) feedOne(event, data string) ([]ir.Event, error) {
	data = strings.TrimSpace(data)
	if data == "" {
		return nil, nil
	}
	if data == doneSentinel {
		// [DONE] 只是传输结束哨兵，不单独代表业务正常完成。
		d.sawDoneSentinel = true
		if d.sawBusinessStop || d.stopReason != "" {
			return d.finishConfirmed(), nil
		}
		return nil, nil
	}

	var chunk wireResponse
	if err := json.Unmarshal([]byte(data), &chunk); err != nil {
		// 帧外层解不开：交 ClassifyBadFrame 按「有没有完整文档已解出来」分类——
		// 纯垃圾帧包裹 ErrSkipFrame（Feed 计数跳过续流），残缺多文档行返回内容
		// 损坏错误（fail-fast，除非 FeedWithSplit 能干净拆开）。
		return nil, codec.ClassifyBadFrame(err, data)
	}
	// 有些实现把错误塞进流内的 chunk 而非独立的 HTTP 状态码。
	var env wireErrorEnvelope
	if json.Unmarshal([]byte(data), &env) == nil && chatWireErrorPresent(&env.Error) {
		d.done = true
		return d.emitErrorOnce(codec.WithRetryAfter(convertError(0, &env.Error), nil)), nil
	}
	// 非标准流内错误帧：SSE event: error 平铺 {message,code,type} 体、或顶层非空字符串
	// error（官方 openai SDK _streaming.py 对字符串 error 与 event=="error" 都会立即
	// 抛错）。此前它们被当成无 content 的空 chunk 吞掉，随后 EOF/[DONE] 误报 premature_eof。
	// 守卫 len(chunk.Choices)==0：携带真实 choices 的数据块绝不当错误帧处理。
	var rawMap map[string]json.RawMessage
	_ = json.Unmarshal([]byte(data), &rawMap)
	rawErr, hasErrKey := rawMap["error"]
	trimErr := strings.TrimSpace(string(rawErr))
	errKeyNonEmpty := hasErrKey && trimErr != "" && trimErr != `""` && trimErr != "null" && trimErr != "{}" && trimErr != "0"
	if (event == "error" || errKeyNonEmpty) && len(chunk.Choices) == 0 {
		d.done = true
		// 1) 字符串 error：包装成标准 message 信封走同源分类，保住原始错误文案。
		var errStr string
		if hasErrKey && json.Unmarshal(rawErr, &errStr) == nil && strings.TrimSpace(errStr) != "" {
			synth, _ := json.Marshal(map[string]any{"error": map[string]any{"message": errStr}})
			return d.emitErrorOnce(DecodeError(0, nil, synth)), nil
		}
		// 2) event == "error" 且为平铺 {message, code, type}：包成 {"error": ...} 复用精确分类。
		if event == "error" && !hasErrKey {
			if _, hasMsg := rawMap["message"]; hasMsg {
				if wrapped, err := json.Marshal(map[string]json.RawMessage{"error": json.RawMessage(data)}); err == nil {
					return d.emitErrorOnce(DecodeError(0, nil, wrapped)), nil
				}
			}
		}
		// 3) 其他形态走 DecodeError 的 SalvagedError/FallbackError 尽力挖消息归类。
		return d.emitErrorOnce(DecodeError(0, nil, []byte(data))), nil
	}

	if chunk.ServiceTier != "" {
		d.serviceTier = chunk.ServiceTier
	}
	if chunk.SystemFingerprint != "" {
		d.fingerprint = chunk.SystemFingerprint
	}
	// 审核回执随独立的 moderation chunk 抵达（choices 为空、顶层带 moderation），
	// 可能出现在流的任意位置：攒下最后一次非空值，收尾帧统一交付。显式 null 不算回执。
	if len(chunk.Moderation) > 0 && string(chunk.Moderation) != "null" {
		d.moderation = chunk.Moderation
	}

	var out []ir.Event
	out = append(out, d.ensureStarted(chunk)...)

	if chunk.Usage != nil {
		d.mergeStreamUsage(*chunk.Usage, data)
	}

	for _, choice := range chunk.Choices {
		// 只处理第一路：IR 是单条响应，n>1 的其余路无处安放。
		// 丢是结构决定的，但必须说出来——客户端为全部候选付了 token。
		if choice.Index != 0 {
			if d.droppedCandIdx == nil {
				d.droppedCandIdx = map[int]bool{}
			}
			d.droppedCandIdx[choice.Index] = true
			continue
		}
		// 音频分片在 finish_reason 收尾块闭合之后仍可能送来最后一帧 expires_at；
		// 它不打开正文块，先于 finishedChoice0 守卫收下，随最终 EvMessageDelta 一并交付。
		d.accumulateAudioDelta(choice.Delta)
		if d.finishedChoice0 {
			// finish_reason 已闭合全部块：后续帧只吸收顶层 usage / service_tier /
			// fingerprint / moderation（这些已在上面合并），忽略迟到 delta 与重复
			// 停因——否则 slot() 会复用已闭合索引发出无开块的孤儿增量，或改写停因。
			if hasPostFinishDeltaPayload(choice.Delta) {
				d.droppedPostFinish++
			}
			continue
		}
		if choice.Delta != nil {
			events, err := d.decodeDelta(*choice.Delta)
			if err != nil {
				return nil, err
			}
			out = append(out, events...)
		}
		// 逐 token 概率没有 IR 槽位，内容带不走：计数经 Notes() 报出。
		// 只认真载荷：null/缺省、以及 content 与 refusal 皆为 null 或空数组的
		// 空壳对象都不算（见 hasChatLogProbsPayload），否则空壳会误报（规则 a）。
		if hasChatLogProbsPayload(choice.LogProbs) {
			d.droppedLogprobs++
		}
		if choice.FinishReason != "" {
			d.stopReason = convertFinishReason(choice.FinishReason)
			if d.stopReason != "" {
				d.sawBusinessStop = true
				d.terminal.SawTerminalSignal = true
				d.terminal.StopReason = d.stopReason
				d.terminal.State = ir.TerminalStateForStopReason(d.stopReason)
			}
			// 块在此闭合，但 message_delta 要等 usage 帧，故不在这里发。
			out = append(out, d.closeAll()...)
			d.finishedChoice0 = true
		}
	}
	return out, nil
}

const maxStreamAudioBytes = 32 << 20

// accumulateAudioDelta 累积官方 chat SSE delta.audio 分片。每片 data 是独立
// base64 载荷，先解码成原始字节拼接再统一编码，避免跨片 base64 padding 错位。
func (d *streamDecoder) accumulateAudioDelta(delta *wireMessage) {
	if delta == nil || len(delta.Audio) == 0 || string(delta.Audio) == "null" {
		return
	}
	var a audioOutput
	if err := json.Unmarshal(delta.Audio, &a); err != nil {
		d.droppedAudioParts++
		return
	}
	d.audioSeen = true
	if a.ID != "" {
		d.audioID = a.ID
	}
	if a.ExpiresAt != 0 {
		d.audioExpiresAt = a.ExpiresAt
	}
	if a.Transcript != "" {
		d.audioTranscript.WriteString(a.Transcript)
	}
	if a.Data != "" {
		b, err := base64.StdEncoding.DecodeString(a.Data)
		if err != nil {
			b, err = base64.RawStdEncoding.DecodeString(a.Data)
		}
		if err != nil || len(d.audioData)+len(b) > maxStreamAudioBytes {
			d.droppedAudioParts++
			return
		}
		d.audioData = append(d.audioData, b...)
	}
}

// hasPostFinishDeltaPayload 判断 finish_reason 之后迟到帧的 delta 是否带了
// 真实载荷（空 delta {}、null content、空串、空数组都不算），用于有损计数。
func hasPostFinishDeltaPayload(delta *wireMessage) bool {
	if delta == nil {
		return false
	}
	if delta.ReasoningContent != "" || delta.Refusal != "" ||
		len(delta.ToolCalls) > 0 || delta.FunctionCall != nil {
		return true
	}
	s := strings.TrimSpace(string(delta.Content))
	return s != "" && s != "null" && s != `""` && s != "[]"
}

// hasChatLogProbsPayload 判定一个 choice 的 logprobs 字段是否真带了逐 token 概率载荷。
// chat 官方 choice.logprobs = anyOf[{content: array|null, refusal: array|null（二者
// required）}, null]：未请求 logprobs 时其规范值是 null；即便请求了，无内容 token 的
// choice（纯 tool_call、或只带 finish_reason 的空 delta 收尾帧）也会给出 content 与
// refusal 皆为 null 或空数组的对象——`{"content":null,"refusal":null}` /
// `{"content":[],"refusal":null}`。这两种空壳都意味着「上游根本没给逐 token 概率」，
// 不能计入丢弃，否则每条这类 choice 都会误报 LogProbsDropNote，违反「注记当且仅当
// 真实丢弃」（假阳性与漏报同样是缺口，规则 a）。与 responses hasLogProbsPayload
// 同款纪律，只是那里 logprobs 是数组（防空数组）、这里 chat 是对象（防空 content/refusal）。
//
// 只有 content 或 refusal 解析出至少一个数组元素才算真载荷；无法解析成对象时（异形/
// 损坏）按「存在」保守计数，交由内容解码路径负责报错——真实丢弃宁可报、不可漏。
// 字符串比较只用来剔掉 null 字面量与空串，不用来判空壳对象。
func hasChatLogProbsPayload(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	if s := strings.TrimSpace(string(raw)); s == "" || s == "null" {
		return false
	}
	var obj struct {
		Content []json.RawMessage `json:"content"`
		Refusal []json.RawMessage `json:"refusal"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return true // 异形/损坏：保守按存在计，宁报勿漏。
	}
	return len(obj.Content) > 0 || len(obj.Refusal) > 0
}

func (d *streamDecoder) ensureStarted(chunk wireResponse) []ir.Event {
	if d.started {
		return nil
	}
	d.started = true
	d.messageID = chunk.ID
	return []ir.Event{{Type: ir.EvMessageStart, MessageID: chunk.ID, Model: chunk.Model,
		ServiceTier: chunk.ServiceTier, SystemFingerprint: chunk.SystemFingerprint,
		Created: chunk.Created}}
}

func (d *streamDecoder) decodeDelta(delta wireMessage) ([]ir.Event, error) {
	var out []ir.Event

	// reasoning_details 中的 Anthropic 凭据（redacted_thinking 密文与 signature）
	// 由 wireMessage.UnmarshalJSON 旁路提取；与非流式 chatThinkingBlocks 对齐，
	// 在流式增量里同样下发，避免跨族 Chat→Anthropic 丢失多轮回放凭据。
	for _, data := range delta.reasoningEncrypted {
		if d.hasOpenSlot {
			out = append(out, ir.Event{Type: ir.EvBlockStop, Index: d.openSlotIdx})
			if d.closedIdx == nil {
				d.closedIdx = map[int]bool{}
			}
			d.closedIdx[d.openSlotIdx] = true
			d.hasOpenSlot = false
			d.openSlotKey = ""
		}
		idx := d.allocIndex()
		if d.closedIdx == nil {
			d.closedIdx = map[int]bool{}
		}
		d.closedIdx[idx] = true
		out = append(out,
			ir.Event{Type: ir.EvBlockStart, Index: idx, Block: &ir.Block{Type: ir.BlockThinking, Thinking: &ir.Thinking{
				Redacted: true, RedactedData: data, SignatureFrom: codec.ProtocolAnthropic,
			}}},
			ir.Event{Type: ir.EvBlockStop, Index: idx},
		)
	}
	// gAAAA 前缀的 OpenAI Responses 加密推理密文：与非流式 chatThinkingBlocks 对齐，
	// 按 responses 族签名下发纯签名思考块（同族出站回放 encrypted_content，异族
	// 出站剥离留注记），绝不冒标为 Anthropic redacted_thinking。此前静默丢弃。
	for _, data := range delta.reasoningResponsesEncrypted {
		if d.hasOpenSlot {
			out = append(out, ir.Event{Type: ir.EvBlockStop, Index: d.openSlotIdx})
			if d.closedIdx == nil {
				d.closedIdx = map[int]bool{}
			}
			d.closedIdx[d.openSlotIdx] = true
			d.hasOpenSlot = false
			d.openSlotKey = ""
		}
		idx := d.allocIndex()
		if d.closedIdx == nil {
			d.closedIdx = map[int]bool{}
		}
		d.closedIdx[idx] = true
		out = append(out,
			ir.Event{Type: ir.EvBlockStart, Index: idx, Block: &ir.Block{Type: ir.BlockThinking, Thinking: &ir.Thinking{
				Signature: data, SignatureFrom: codec.ProtocolResponses,
			}}},
			ir.Event{Type: ir.EvBlockStop, Index: idx},
		)
	}
	if delta.ReasoningContent != "" {
		idx, opened := d.slot("reasoning", ir.BlockThinking)
		out = append(out, opened...)
		out = append(out, ir.Event{Type: ir.EvThinkingDelta, Index: idx, Text: delta.ReasoningContent})
	}
	if delta.reasoningSignature != "" {
		// 纯签名帧只附着到仍开着的 reasoning 槽位，使 signature_delta 落在该思考块
		// 闭块之前。reasoning 已闭块（例如正文或工具调用已开始后才收到迟到的
		// reasoning_details 签名）时绝不能经 slot() 重开新 thinking 槽位：否则会把
		// 一个 detached 签名变成正文/工具块之后的空思考块，Anthropic 重放拒空思考块。
		if d.hasOpenSlot && d.openSlotKey == "reasoning" {
			out = append(out, ir.Event{Type: ir.EvSigDelta, Index: d.openSlotIdx, Text: delta.reasoningSignature, SignatureFrom: codec.ProtocolAnthropic})
		} else {
			d.notes = append(d.notes, "dropped late reasoning signature detail after reasoning block closed")
		}
	}
	if delta.reasoningAltDropped {
		d.droppedReasoningAlt++
	}

	if delta.Refusal != "" {
		// 拒绝正文自成一块：并入 text 槽位会让客户端把拒绝渲染成普通
		// 回答，只凭 finish_reason 无法区分「模型拒绝了」与「模型这么答的」。
		idx, opened := d.slot("refusal", ir.BlockRefusal)
		out = append(out, opened...)
		out = append(out, ir.Event{Type: ir.EvTextDelta, Index: idx, Text: delta.Refusal})
	}

	if len(delta.Content) > 0 {
		blocks, err := decodeContent(delta.Content)
		if err != nil {
			return nil, ir.NewError(ir.ErrUpstream, 0, "",
				fmt.Sprintf("undecodable delta content: %v", err))
		}
		for _, b := range blocks {
			if b.Type != ir.BlockText {
				// 非文本 part（图片/音频/文件）：中立的流式表示只转发文本，
				// 这类 part 无处安放只能跳过——计数经 Notes() 报出，不静默。
				// 与 responses droppedMsgParts / gemini droppedUnknownParts 同口径。
				d.droppedContentParts++
				continue
			}
			if b.Text == "" {
				// 空文本块本就没有内容可转发，跳过但不算丢失、不计数。
				continue
			}
			idx, opened := d.slot("text", ir.BlockText)
			out = append(out, opened...)
			out = append(out, ir.Event{Type: ir.EvTextDelta, Index: idx, Text: b.Text})
		}
	}

	// 标注随正文增量在 delta.annotations 上到达。只挂到已存在的正文槽位：
	// 没收到过正文就分配一个块，客户端会多出一个空文本块，而标注与正文
	// 分离后偏移量全部失效。
	// 先冲刷早到且已等到正文槽位的引用，再处理本帧内联标注，保持到达顺序。
	if len(d.pendingCitations) > 0 {
		if idx, ok := d.slots["text"]; ok {
			out = append(out, ir.Event{Type: ir.EvCitation, Index: idx, Citations: d.pendingCitations})
			d.pendingCitations = nil
		}
	}
	if cs := decodeAnnotations(delta.Annotations); len(cs) > 0 {
		fresh := d.freshCitations(cs)
		if len(fresh) > 0 {
			if idx, ok := d.slots["text"]; ok {
				out = append(out, ir.Event{Type: ir.EvCitation, Index: idx, Citations: fresh})
			} else {
				// 正文槽位尚未开启：先暂存（已记入 seenCitations，后续累积帧不会重复入队），
				// 若到流结束仍没等到正文槽位再由 Notes() 按 no text block to attach 报出。
				d.pendingCitations = append(d.pendingCitations, fresh...)
			}
		}
	}

	toolCalls := delta.ToolCalls
	if len(toolCalls) == 0 && delta.FunctionCall != nil {
		// 废弃流式形态（delta.function_call）：无 index/id 可带，Index 留 nil
		// 让 decodeToolCalls 退回数组下标 0，name/arguments 碎片并入同一条
		// pending 轨道照常聚合，id 在收尾由合成逻辑补齐并经 Notes() 报出。
		// 丢弃等于让旧兼容上游的调用整段蒸发。
		toolCalls = []wireToolCall{{Function: *delta.FunctionCall}}
	}
	if len(toolCalls) > 0 && d.hasOpenSlot {
		// 工具调用使用独立块索引，不经过 slot()。若不在工具增量前闭合当前
		// 正文/思考槽，后续正文增量会复用旧索引写到工具块之后（生命周期重叠
		// 且跨工具拼回同一文本块），与 slot() 的切槽闭合契约不一致。
		out = append(out, ir.Event{Type: ir.EvBlockStop, Index: d.openSlotIdx})
		if d.closedIdx == nil {
			d.closedIdx = map[int]bool{}
		}
		d.closedIdx[d.openSlotIdx] = true
		d.hasOpenSlot = false
		d.openSlotKey = ""
	}
	calls, err := d.decodeToolCalls(toolCalls)
	if err != nil {
		return nil, err
	}
	out = append(out, calls...)
	return out, nil
}

// maxToolSlots 是一次响应里工具调用槽位数的上限。
//
// 槽位按上游给的 index 与 id 建键，两者都不校验，于是上游一个跳号 bug 会变成
// 本服务的内存增长。真实响应的并行调用数是「个」到「几十个」的量级。
//
// 与聚合器的块数上限同值但各包一份常量：让 codec 去 import ir 的未导出常量做
// 不到，而导出它会把一个内部判据变成跨包契约。
const maxToolSlots = 4096

// decodeToolCalls 累积工具调用分片。
func (d *streamDecoder) decodeToolCalls(calls []wireToolCall) ([]ir.Event, error) {
	var out []ir.Event
	for i, tc := range calls {
		pos := i
		n := pos
		if tc.Index != nil {
			n = *tc.Index
		} else if mapped, ok := d.omittedToolKeys[pos]; ok {
			// 漏 index 且此前已把该数组位置重映射过：沿映射找回所属槽。
			n = mapped
		}

		nameFrag := tc.Function.Name
		inputFrag := tc.Function.Arguments
		isCustom := tc.Type == "custom" || tc.Custom != nil
		if isCustom {
			if tc.Custom != nil {
				nameFrag = tc.Custom.Name
				inputFrag = tc.Custom.Input
			}
		}

		var slot *toolSlot
		if tc.ID != "" {
			// 非空 id 优先于 index：同一 id 跨 index（或漏 index）到达时并回原槽。
			if byID := d.byID[tc.ID]; byID != nil {
				old := d.toolSlots[n]
				slot = byID
				if tc.Index != nil && old != byID {
					// 本分片带的显式 index 与该 id 首次出现时的不同：归到 id 槽位并报说明。
					d.notes = append(d.notes, mergedToolNote)
					if old == nil {
						// 该 index 还空着：指向同一槽位，后续不带 id 的分片沿 index 找回。
						d.toolSlots[n] = byID
					}
				}
				if tc.Index == nil && old == nil {
					// 无 index 分片经 id 找回槽位：只在原位置空闲时补锚点，绝不覆盖同数组
					// 位置上已锚定的另一次调用；也不改写 omittedToolKeys（保持最近重映射槽位
					// 作为后续无 id 无 index 续片的去向，与 CLIProxyAPI 口径一致）。
					d.toolSlots[n] = byID
				}
			} else if existing := d.toolSlots[n]; existing != nil && existing.id != "" && existing.id != tc.ID {
				// 位置被另一个非空 id 占用：上游把 index（或数组位置）复用给了下一次调用。
				// 分新槽记位置重映射（rewrote 无损），绝不把两次入参并成一份 JSON。
				var err error
				if tc.Index != nil {
					// 显式 index 复用：新槽锚在原 index 上（与该位置后续无 id 续片保持一致），
					// 未宣告的旧槽从 map 摘下后由收尾丢弃，已宣告的旧块由 Finish 正常闭合。
					slot, err = d.newToolSlot(n, n)
				} else {
					// 漏 index 撞数组位置：分配独立负键锚定新槽，不覆盖原槽在 toolSlots[pos]
					// 的锚点；数组位置映射改指新槽（CLIProxyAPI OmittedToolCallIndexes 口径）。
					d.omitSlotSeq--
					key := d.omitSlotSeq
					slot, err = d.newToolSlot(key, key)
					d.omittedToolKeys[pos] = key
				}
				if err != nil {
					return nil, err
				}
				d.notes = append(d.notes, noteToolSlotRemap)
			}
		} else if existing := d.toolSlots[n]; existing != nil {
			// 空 id 分片：漏 index、无 id、新名字且前一调用入参已是完整 JSON 时，是数组
			// 位置上紧接的下一次调用而非名字分片，分新槽重映射避免拼出串名或串参。
			if tc.Index == nil && nameFrag != "" && existing.name != "" &&
				existing.name != nameFrag && !strings.HasPrefix(nameFrag, existing.name) &&
				!strings.HasPrefix(existing.name, nameFrag) &&
				existing.raw.Len() > 0 && json.Valid([]byte(existing.raw.String())) {
				d.omitSlotSeq--
				key := d.omitSlotSeq
				var err error
				slot, err = d.newToolSlot(key, key)
				if err != nil {
					return nil, err
				}
				d.omittedToolKeys[pos] = key
				d.notes = append(d.notes, noteToolSlotRemap)
			}
		}

		if slot == nil {
			if existing := d.toolSlots[n]; existing != nil {
				slot = existing
			} else {
				var err error
				slot, err = d.newToolSlot(n, n)
				if err != nil {
					return nil, err
				}
				if tc.Index == nil {
					d.omittedToolKeys[pos] = n
				}
			}
		}

		// 只有非空值才回填：后续分片的这两个字段通常是空串，覆盖会抹掉首片给的值。
		if tc.ID != "" {
			slot.id = tc.ID
			d.byID[tc.ID] = slot
		}
		if isCustom {
			// custom 调用（type=custom）的名字与入参在 custom 槽位：type 只在首片带，
			// 后续片只带 custom.input，两种线索任一命中都认作 custom（与非流式同口径）。
			slot.custom = true
		}
		if !slot.announced {
			// block_start 只有一次机会带 name：宣告前拼接名字分片（「get_」+「weather」），
			// 同时兼容重发累计全名（「get_」→「get_weather」或重发同名）不重复拼接；
			// 宣告后忽略名字分片，避免已下发给客户端的名字漂移。
			slot.name = mergeToolNameFrag(slot.name, nameFrag)
		}

		slot.raw.WriteString(inputFrag)
		if slot.announced {
			if inputFrag != "" {
				out = append(out, ir.Event{
					Type: ir.EvToolInput, Index: slot.index, Text: inputFrag})
			}
			continue
		}
		if slot.sig == "" {
			if sig := explicitToolThoughtSignature(tc); sig != "" {
				slot.sig = sig
			}
		}
		slot.pending.WriteString(inputFrag)
		// 名字未到齐时不抢发半名块：等已有入参缓冲（参数先到或本片带参数）再宣告，
		// 入参始终不带的纯名字调用由收尾 announcePending 兜底宣告（不报缓冲注记）。
		if slot.name != "" && slot.pending.Len() > 0 {
			out = append(out, d.announce(slot)...)
		}
	}
	return out, nil
}

// newToolSlot 分配一个 IR 块索引与内部锚定键，并登记进 toolSlots[key]。
// 沿用 maxToolSlots 内存闸门：超上限整条流报错，不静默丢调用。
func (d *streamDecoder) newToolSlot(key, anchor int) (*toolSlot, error) {
	if len(d.toolSlots) >= maxToolSlots {
		return nil, ir.NewError(ir.ErrUpstream, 0, "",
			fmt.Sprintf("upstream response exceeds the %d tool call limit", maxToolSlots))
	}
	slot := &toolSlot{index: d.allocIndex(), slotKey: anchor}
	d.toolSlots[key] = slot
	return slot, nil
}

// mergeToolNameFrag 把一片非空名字增量并入已累积名字。
func mergeToolNameFrag(cur, frag string) string {
	if frag == "" || strings.HasPrefix(cur, frag) {
		// frag 已被 cur 包含（重复前缀或空串）：保留 cur。
		return cur
	}
	if strings.HasPrefix(frag, cur) {
		// frag 以 cur 为前缀（「get_」→「get_weather」或全名重发）：采用更长的 frag。
		return frag
	}
	return cur + frag
}

// noteToolSlotRemap 是工具槽位位置重映射的无损说明（rewrote 前缀不报损）。
const noteToolSlotRemap = "rewrote tool call slot position (remapped a reused or omitted upstream tool_calls index to a separate slot so colliding calls keep distinct identities and arguments)"

// announce 发出块开启帧并把缓冲的入参一次性放出。
// id 到这一刻仍缺失就合成一个：另外三个协议都要靠它把结果回指到调用。
func (d *streamDecoder) announce(slot *toolSlot) []ir.Event {
	// 幂等守卫：同一 id 跨 index 合并后 toolSlots 会有多个键指向同一未宣告指针，
	// 收尾批量宣告必须保证每个槽最多发一次 block_start，不抹掉已缓冲入参。
	if slot.announced {
		return nil
	}
	if slot.id == "" {
		slot.id = d.synthCallID(slot.name)
	}
	slot.announced = true
	// id 里完整到达的 __thought__ 后缀在此剥净并取出签名（兄弟分片缺签名时不强塞）。
	cleanID, idSuffix := splitThoughtID(slot.id)
	sig := slot.sig
	if sig == "" && validGeminiToolSignature(idSuffix) {
		sig = idSuffix
	}
	tu := &ir.ToolUse{ID: cleanID, Name: slot.name}
	if sig != "" {
		tu.Signature = sig
		tu.SignatureFrom = codec.ProtocolGemini
	}
	if slot.custom {
		// 带上形态：聚合器据此把累积的入参原文落进 InputText 并补 {"input":…}
		// 投影，而不是当 JSON 参数（与 responses 流式 custom_tool_call 同口径）。
		tu.Kind = ir.ToolCustom
	}
	out := []ir.Event{{
		Type:  ir.EvBlockStart,
		Index: slot.index,
		Block: &ir.Block{Type: ir.BlockToolUse, ToolUse: tu},
	}}
	if slot.pending.Len() > 0 {
		out = append(out, ir.Event{
			Type: ir.EvToolInput, Index: slot.index, Text: slot.pending.String()})
		// 缓冲已经放出，清掉：这里的语义是「交出所有权」，后续分片重新攒。
		slot.pending.Reset()
	}
	return out
}

func (d *streamDecoder) synthCallID(name string) string {
	d.callCounter++
	d.synthIDs++
	return codec.SynthToolID(d.messageID, name, d.callCounter)
}

// slot 取当前语义槽对应的块索引；切到不同语义槽时先闭合前一个语义块再开新块，
// 避免跨段同名内容并回已越过其它块的位置或造成块生命周期重叠。
func (d *streamDecoder) slot(key string, kind ir.BlockType) (int, []ir.Event) {
	if d.hasOpenSlot && d.openSlotKey == key {
		if idx, ok := d.slots[key]; ok {
			return idx, nil
		}
	}
	var out []ir.Event
	if d.hasOpenSlot {
		out = append(out, ir.Event{Type: ir.EvBlockStop, Index: d.openSlotIdx})
		if d.closedIdx == nil {
			d.closedIdx = map[int]bool{}
		}
		d.closedIdx[d.openSlotIdx] = true
		d.hasOpenSlot = false
		d.openSlotKey = ""
	}
	// 工具块不经过 openSlot（可并行交错），但从工具切回正文/思考槽时必须先把
	// 已宣告且未闭合的工具块按索引顺序闭合，否则下游（如 Anthropic）会收到
	// content_block_start(新文本块) 早于前一个 tool_use 的 content_block_stop。
	if len(d.toolSlots) > 0 {
		openTool := map[int]bool{}
		for _, ts := range d.toolSlots {
			if ts != nil && ts.announced && !d.closedIdx[ts.index] {
				openTool[ts.index] = true
			}
		}
		for _, idx := range d.order {
			if openTool[idx] {
				out = append(out, ir.Event{Type: ir.EvBlockStop, Index: idx})
				if d.closedIdx == nil {
					d.closedIdx = map[int]bool{}
				}
				d.closedIdx[idx] = true
			}
		}
	}
	idx := d.allocate(key)
	d.hasOpenSlot = true
	d.openSlotKey = key
	d.openSlotIdx = idx
	return idx, append(out, ir.Event{Type: ir.EvBlockStart, Index: idx, Block: &ir.Block{Type: kind}})
}

func (d *streamDecoder) allocate(key string) int {
	idx := d.allocIndex()
	d.slots[key] = idx
	return idx
}

func (d *streamDecoder) allocIndex() int {
	idx := d.next
	d.next++
	d.order = append(d.order, idx)
	return idx
}

func (d *streamDecoder) citationKey(c ir.Citation) string {
	return fmt.Sprintf("%s\x00%s\x00%d\x00%d", c.URL, c.Title, c.Start, c.End)
}

func (d *streamDecoder) freshCitations(cs []ir.Citation) []ir.Citation {
	if d.seenCitations == nil {
		d.seenCitations = map[string]bool{}
	}
	fresh := make([]ir.Citation, 0, len(cs))
	for _, c := range cs {
		k := d.citationKey(c)
		if d.seenCitations[k] {
			continue
		}
		d.seenCitations[k] = true
		fresh = append(fresh, c)
	}
	return fresh
}

func (d *streamDecoder) closeAll() []ir.Event {
	var out []ir.Event
	if len(d.pendingCitations) > 0 {
		if idx, ok := d.slots["text"]; ok {
			out = append(out, ir.Event{Type: ir.EvCitation, Index: idx, Citations: d.pendingCitations})
			d.pendingCitations = nil
		}
	}
	if d.hasOpenSlot {
		out = append(out, ir.Event{Type: ir.EvBlockStop, Index: d.openSlotIdx})
		if d.closedIdx == nil {
			d.closedIdx = map[int]bool{}
		}
		d.closedIdx[d.openSlotIdx] = true
		d.hasOpenSlot = false
		d.openSlotKey = ""
	}
	out = append(out, d.announcePending()...)
	for _, idx := range d.order {
		if d.closedIdx[idx] {
			continue
		}
		out = append(out, ir.Event{Type: ir.EvBlockStop, Index: idx})
	}
	d.order = nil
	return out
}

// announcePending 给流结束时 name 仍未到达的工具槽位补宣告。
// 静默丢掉整个调用更糟：客户端会看到一次没有工具调用的回答，
// 而上游其实已经决定调用工具了。
func (d *streamDecoder) announcePending() []ir.Event {
	pending := make([]*toolSlot, 0, len(d.toolSlots))
	seen := make(map[*toolSlot]bool, len(d.toolSlots))
	for _, slot := range d.toolSlots {
		if !slot.announced && !seen[slot] {
			seen[slot] = true
			pending = append(pending, slot)
		}
	}
	// map 遍历无序，按块索引排出确定顺序。
	sort.Slice(pending, func(i, j int) bool { return pending[i].index < pending[j].index })

	var out []ir.Event
	for _, slot := range pending {
		if slot.name == "" {
			slot.name = unknownToolName
		}
		// 残缺入参原样进 IR，不清空：{} 会把一次截断的调用伪装成合法的
		// 无参调用，聚合器的 IncompleteTools 就再也判不出来。IR 槽位是
		// 字符串形态，装得下原文。
		out = append(out, d.announce(slot)...)
	}
	return out
}

// unknownToolName 是 name 始终未到达时的占位名。
const unknownToolName = "unknown_tool"

// mergedToolNote 是同 id 跨 index 合并的说明。
const mergedToolNote = "merged tool call fragments that arrived under different indexes " +
	"(matched by call id)"

// Notes 实现 codec.StreamNotes。
//
// 多候选说明在这里生成而不在 Feed 里 append：数字要的是整流的结论，
// 逐帧 append 会让每帧一条、去重挡不住。
func (d *streamDecoder) Notes() []string {
	notes := d.notes
	if len(d.droppedCandIdx) > 0 {
		notes = append(notes, codec.DroppedCandidatesNote(len(d.droppedCandIdx)))
	}
	if d.droppedLogprobs > 0 {
		notes = append(notes, codec.LogProbsDropNote(d.droppedLogprobs))
		d.droppedLogprobs = 0
	}
	if d.synthIDs > 0 {
		// 合成 id 是本服务的判断，客户端有权知道上游原样没给 id——
		// 同一条对话里这个 id 再也不会出现第二次。
		notes = append(notes, fmt.Sprintf(
			"synthesized an id for %d streamed tool call(s) that ended without one: "+
				"the upstream never sent an id, and the call would otherwise have been dropped",
			d.synthIDs))
		d.synthIDs = 0
	}
	if d.droppedBadFrames > 0 {
		notes = append(notes, codec.BadFrameSkipNote(d.droppedBadFrames))
		d.droppedBadFrames = 0
	}
	if d.droppedContentParts > 0 {
		notes = append(notes, codec.DroppedStreamContentPartsNote(d.droppedContentParts))
		d.droppedContentParts = 0
	}
	if total := d.droppedCitations + len(d.pendingCitations); total > 0 {
		// 未冲刷的 pendingCitations 不在此处清空（后续正文帧仍可能落上），
		// 只按当前仍未挂上的条数报注记，与 round79 立即查询 Notes() 的锁一致。
		notes = append(notes, codec.DroppedCitationsNote(total))
		d.droppedCitations = 0
	}
	if d.droppedPostFinish > 0 {
		notes = append(notes, fmt.Sprintf(
			"dropped %d chat stream delta chunk(s) received after finish_reason: blocks were already closed and late content cannot be delivered",
			d.droppedPostFinish))
		d.droppedPostFinish = 0
	}
	if d.droppedAudioParts > 0 {
		notes = append(notes, fmt.Sprintf(
			"dropped %d chat stream audio delta part(s) that were undecodable or exceeded the audio size budget", d.droppedAudioParts))
		d.droppedAudioParts = 0
	}
	if d.droppedReasoningAlt > 0 {
		notes = append(notes, alternateReasoningNote(d.droppedReasoningAlt))
		d.droppedReasoningAlt = 0
	}
	return codec.DedupeNotes(notes)
}

// finish 按终止契约收尾：仅在已确认 finish_reason 时冲刷真实终止原因；
// 未见 finish_reason 的 EOF（含仅有 [DONE]）一律走 PrematureEOF 错误。
func (d *streamDecoder) finish() []ir.Event {
	if d.done || d.irHalted {
		return nil
	}
	if d.sawBusinessStop || d.stopReason != "" {
		return d.finishConfirmed()
	}
	d.done = true
	d.terminal.State = ir.TerminalPrematureEOF
	return d.emitErrorOnce(codec.PrematureEOFError())
}

func (d *streamDecoder) finishConfirmed() []ir.Event {
	if d.done || d.irHalted {
		return nil
	}
	d.done = true
	out := d.closeAll()
	// R8-12 收齐 tool_calls 后复核停因：上游给 finish_reason:"stop" 但输出里带
	// 完整工具调用时升为 tool_use（部分兼容上游的常态），避免客户端拿到 end_turn
	// 不执行工具；length / content_filter 等截断与安全停因不升格。
	sr := d.stopReason
	if (sr == ir.StopEndTurn || sr == "") && d.hasCompleteToolCall() {
		sr = ir.StopToolUse
	}
	delta := ir.Event{Type: ir.EvMessageDelta, StopReason: sr, Usage: d.usage,
		ServiceTier: d.serviceTier, SystemFingerprint: d.fingerprint, Moderation: d.moderation}
	if d.audioSeen {
		delta.Audio = &ir.AudioOutput{
			ID: d.audioID, Data: base64.StdEncoding.EncodeToString(d.audioData),
			ExpiresAt: d.audioExpiresAt, Transcript: d.audioTranscript.String(),
		}
	}
	d.terminal.SawTerminalSignal = true
	d.terminal.StopReason = delta.StopReason
	d.terminal.State = ir.TerminalStateForStopReason(delta.StopReason)
	d.terminal.Usage = d.usage
	if !d.sawDoneSentinel {
		d.notes = append(d.notes,
			"upstream stream ended after finish_reason without [DONE] sentinel; completed business termination with recorded stop_reason preserved")
	}
	return append(out, delta, ir.Event{Type: ir.EvMessageStop})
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
	if d.terminal.Usage == nil && d.usage != nil {
		d.terminal.Usage = d.usage
	}
	return d.terminal.Clone()
}

// hasCompleteToolCall 判本次流是否收齐过至少一个名字非空、参数完整的工具调用。
func (d *streamDecoder) hasCompleteToolCall() bool {
	for _, s := range d.toolSlots {
		if s.name == "" {
			continue
		}
		if s.custom || s.raw.Len() == 0 || json.Valid([]byte(s.raw.String())) {
			return true
		}
	}
	return false
}

// Finish 处理上游流结束时的收尾（正常终止冲刷或 PrematureEOF 错误）。
func (d *streamDecoder) Finish() []ir.Event { return d.finish() }

// DecodeResponse 解非流式响应。数据面对上游一律流式，
// 这条路径只在探测与 count_tokens 之类的接口用到。
func DecodeResponse(body []byte) (*ir.Response, error) {
	resp, _, err := DecodeResponseLossy(body)
	return resp, err
}

// DecodeResponseLossy 实现 codec.LossyResponseDecoder。
func DecodeResponseLossy(body []byte) (*ir.Response, []string, error) {
	var w wireResponse
	if err := json.Unmarshal(body, &w); err != nil {
		return nil, nil, ir.NewError(ir.ErrUpstream, 0, "",
			fmt.Sprintf("undecodable response: %v", err))
	}
	// 怪异上游会以 200 返回 {"error":{...}}：choices 为空，照解下去产出
	// 一份零内容的伪造成功，调用方据此记账并报告正常结束。判据与归类
	// 都和流式错误帧同源（feedOne / DecodeError），口径不另起一份。
	var env wireErrorEnvelope
	if json.Unmarshal(body, &env) == nil && chatWireErrorPresent(&env.Error) {
		return nil, nil, codec.WithRetryAfter(convertError(0, &env.Error), nil)
	}
	out := &ir.Response{ID: w.ID, Model: w.Model, Content: []ir.Block{},
		ServiceTier: w.ServiceTier, SystemFingerprint: w.SystemFingerprint,
		Created: w.Created}
	// 官方非流式 ChatCompletion 的 moderation / metadata 回执落进 IR：moderation
	// 是 moderated completions 的审核结果、metadata 是客户端关联键值的回显，此前
	// wireResponse 未建模两键，被 json.Unmarshal 静默吞掉。显式 null / 空 map 等同
	// 没给，不占位（判据与 responses decode 同源）。
	if len(w.Moderation) > 0 && string(w.Moderation) != "null" {
		out.ResponsesModeration = w.Moderation
	}
	if len(w.Metadata) > 0 {
		out.ClientMetadata = w.Metadata
	}
	if w.Usage != nil {
		out.Usage = convertUsage(*w.Usage)
	}
	// 选定承载候选：优先 index 0，上游没给 0（如只回 2、5）时退到最小非空 index，
	// 而不是把整份回答丢成空白。丢掉的候选按不同索引计路数，不按最大 index 虚报。
	targetIdx := -1
	for _, choice := range w.Choices {
		if choice.Message == nil {
			continue
		}
		if targetIdx == -1 || choice.Index == 0 || (targetIdx != 0 && choice.Index < targetIdx) {
			targetIdx = choice.Index
		}
	}
	droppedIdx := map[int]bool{}
	for _, choice := range w.Choices {
		if choice.Message != nil && choice.Index != targetIdx {
			droppedIdx[choice.Index] = true
		}
	}
	logprobs := 0
	droppedCitations := 0
	droppedReasoningAlt := 0
	for _, choice := range w.Choices {
		if choice.Index != targetIdx || choice.Message == nil {
			continue
		}
		// 逐 token 概率没有 IR 槽位：只探测计数、经注记报出。判据与流式相同
		// （hasChatLogProbsPayload），空壳对象/null/缺省都不算载荷，避免误报。
		if hasChatLogProbsPayload(choice.LogProbs) {
			logprobs++
		}
		out.StopReason = convertFinishReason(choice.FinishReason)
		m := *choice.Message
		// 模型音频输出只在非流式响应的 message.audio 上出现，收下四键：
		// id 是客户端下一轮回传的凭证，data/transcript 是本体与转写。
		if len(m.Audio) > 0 && string(m.Audio) != "null" {
			var a audioOutput
			if json.Unmarshal(m.Audio, &a) == nil {
				out.Audio = &ir.AudioOutput{
					ID: a.ID, Data: a.Data, ExpiresAt: a.ExpiresAt, Transcript: a.Transcript,
				}
			}
		}
		out.Content = append(out.Content, chatThinkingBlocks(&m)...)
		if m.reasoningAltDropped {
			droppedReasoningAlt++
		}
		blocks, err := decodeAssistantContent(m.Content)
		if err != nil {
			return nil, nil, ir.NewError(ir.ErrUpstream, 0, "",
				fmt.Sprintf("undecodable response content: %v", err))
		}
		blocks, dropped := attachCitations(blocks, decodeAnnotations(m.Annotations))
		droppedCitations += dropped
		out.Content = append(out.Content, blocks...)
		// 拒绝正文是独立槽位：官方在拒绝时把 content 置 null、正文放
		// refusal。不读会让客户端收到终止原因却内容为空，像成功的空回复。
		if m.Refusal != "" {
			out.Content = append(out.Content, ir.Block{Type: ir.BlockRefusal, Text: m.Refusal})
		}
		for _, tc := range m.ToolCalls {
			out.Content = append(out.Content, ir.Block{Type: ir.BlockToolUse, ToolUse: toolUseFromCall(tc)})
		}
		if len(m.ToolCalls) == 0 && m.FunctionCall != nil {
			// 废弃形态但载荷在手：不读则旧兼容上游的整段调用蒸发。name 为空
			// 不丢整条——与流式 announcePending 同款补 unknown_tool 占位，否则
			// 上游「决定调用工具却没给名字」时 arguments 载荷会在此静默蒸发，
			// 而流式路径保全，同一丢弃两路分叉（违反流式/非流式同损同报）。
			name := m.FunctionCall.Name
			if name == "" {
				name = unknownToolName
			}
			out.Content = append(out.Content, ir.Block{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{
				Name:  name,
				Input: m.FunctionCall.Arguments,
			}})
		}
	}
	// 缺 id/name 的非流式工具块补占位（与流式 synthCallID / unknown_tool 同源），
	// 否则回编 Anthropic 等强制非空 id/name 的协议时产出空串，被官方 SDK 校验拒绝。
	synthSeq := 0
	for i := range out.Content {
		b := &out.Content[i]
		if b.Type != ir.BlockToolUse || b.ToolUse == nil {
			continue
		}
		tu := b.ToolUse
		if tu.Kind != ir.ToolCustom && tu.Name == "" {
			tu.Name = unknownToolName
		}
		if tu.ID == "" {
			synthSeq++
			tu.ID = codec.SynthToolID(out.ID, tu.Name, synthSeq)
		}
	}
	// R8-12 与非流式/聚合器同契约：finish_reason:"stop" + 完整 tool_calls 升 tool_use，
	// 截断与安全停因不升。
	hasCompleteTool := false
	for _, b := range out.Content {
		if b.Type == ir.BlockToolUse && b.ToolUse != nil && b.ToolUse.Name != "" &&
			(b.ToolUse.Kind == ir.ToolCustom || b.ToolUse.Input == "" || json.Valid([]byte(b.ToolUse.Input))) {
			hasCompleteTool = true
			break
		}
	}
	if hasCompleteTool && (out.StopReason == ir.StopEndTurn || out.StopReason == "") {
		out.StopReason = ir.StopToolUse
	}
	var notes []string
	if len(droppedIdx) > 0 {
		notes = append(notes, codec.DroppedCandidatesNote(len(droppedIdx)))
	}
	if logprobs > 0 {
		notes = append(notes, codec.LogProbsDropNote(logprobs))
	}
	if droppedCitations > 0 {
		notes = append(notes, codec.DroppedCitationsNote(droppedCitations))
	}
	if droppedReasoningAlt > 0 {
		notes = append(notes, alternateReasoningNote(droppedReasoningAlt))
	}
	return out, notes, nil
}

func DecodeError(status int, header http.Header, body []byte) *ir.Error {
	var env wireErrorEnvelope
	// 字段类型不匹配不算「什么都没解到」：外层 body 已是合法 JSON，Go 的
	// 解码器记下类型错误后仍会解完其余键——message 写成数字（部分代理的
	// 形态）时，解得好的 code/type 不能跟着一起丢，归因靠的是它们。
	_ = json.Unmarshal(body, &env)
	if chatWireErrorPresent(&env.Error) {
		return codec.WithRetryAfter(codec.WithParam(convertError(status, &env.Error), body), header)
	}
	code := env.Error.Type
	if code == "" {
		code = errorCode(env.Error.Code)
	}
	if code != "" {
		return codec.WithRetryAfter(codec.WithParam(
			codec.SalvagedError(status, body, code), body), header)
	}
	// 本协议的兼容实现最多，错误体形状五花八门：先尽力挖消息，
	// 挖不到才回落状态码描述。
	return codec.WithRetryAfter(codec.WithParam(codec.FallbackError(status, body), body), header)
}

func chatWireErrorPresent(e *wireError) bool {
	return e != nil && (e.Message != "" || e.Type != "" || errorCode(e.Code) != "")
}

// backfillStreamDocumentedStatus 在流内错误帧（status==0，无真实 HTTP 状态）为官方文档的
// 专属错误码补回 403/413/409，与 anthropic convertError 同口径；不覆盖真实 HTTP 状态或
// 已确定的特殊码（如 529）。
func backfillStreamDocumentedStatus(status int, effStatus int, rawCode, typ string) int {
	if status != 0 || (effStatus != 0 && effStatus != status) {
		return effStatus
	}
	for _, cand := range []string{strings.ToLower(strings.TrimSpace(rawCode)), strings.ToLower(strings.TrimSpace(typ))} {
		var next int
		switch cand {
		case "permission_error":
			next = 403
		case "request_too_large":
			next = 413
		case "conflict_error":
			next = 409
		}
		if next != 0 {
			return next
		}
	}
	return effStatus
}

func convertError(status int, e *wireError) *ir.Error {
	if e == nil {
		return ir.NewError(codec.KindForStatus(status, ""), status, "", "upstream error without detail")
	}
	// err.Code 存原 code（缺 code 时才落 type）；分类 code 优先于 type 双查，
	// 避免 invalid_request_error 的 type 盖掉 context_length_exceeded 或数字 429。
	rawCode := strings.TrimSpace(errorCode(e.Code))
	outCode := rawCode
	if outCode == "" {
		outCode = e.Type
	}
	// 消息位上可能是被字符串化的下游错误体，取出里面的真消息再归类：
	// 上下文超限的判定要看消息文本，读到一串转义引号就判不出来了。
	msg := codec.RefineMessage(e.Message)
	kind, effStatus := codec.KindForCodeAndType(status, rawCode, e.Type, msg)
	effStatus = backfillStreamDocumentedStatus(status, effStatus, rawCode, e.Type)
	if msg == "" {
		if outCode != "" {
			msg = "upstream error: " + outCode
		} else {
			msg = codec.StatusMessage(effStatus, nil)
		}
	}
	out := ir.NewError(kind, effStatus, outCode, msg)
	out.Param = e.Param
	return out
}

// errorCode 取 code 的文本形式：各家有时给字符串有时给数字。
func errorCode(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	return strings.Trim(string(raw), `"`)
}

func convertUsage(u wireUsage) ir.Usage {
	out := ir.Usage{
		InputTokens:  u.PromptTokens,
		OutputTokens: u.CompletionTokens,
	}
	// 与 responses.convertUsage 的 total-input 差值回退一致（uni-api / The-NeXT-AI 同规则）：
	// 上游给全 prompt_tokens 与 total_tokens 而未给有效 completion_tokens（缺省或 0）时按差额补齐输出。
	// 必须在下面减缓存之前用含缓存的 gross prompt_tokens 相减。
	if out.OutputTokens == 0 && u.TotalTokens > u.PromptTokens {
		out.OutputTokens = u.TotalTokens - u.PromptTokens
	}
	// 几种缓存字段名同义，按优先级取第一个非零的。
	if u.PromptTokensDetails != nil {
		out.CacheReadTokens = u.PromptTokensDetails.CachedTokens
		out.PromptAudioTokens = u.PromptTokensDetails.AudioTokens
		// 缓存写入量的官方位置在嵌套位，优先于下面的顶层兼容别名。
		out.CacheWriteTokens = u.PromptTokensDetails.CacheWriteTokens
		// 输入按模态的细分：图片与文本单价不同，读进来才能对账多模态成本。
		out.PromptImageTokens = u.PromptTokensDetails.ImageTokens
		out.PromptTextTokens = u.PromptTokensDetails.TextTokens
	}
	if out.CacheReadTokens == 0 {
		out.CacheReadTokens = u.PromptCacheHitTokens
	}
	if out.CacheReadTokens == 0 {
		out.CacheReadTokens = u.CacheReadInputTokens
	}
	// 官方嵌套位没给时，回落到兼容层的两个顶层别名。
	if out.CacheWriteTokens == 0 {
		out.CacheWriteTokens = u.CacheWriteTokens
	}
	if out.CacheWriteTokens == 0 {
		out.CacheWriteTokens = u.CacheCreationTokens
	}
	if out.CacheWriteTokens == 0 {
		out.CacheWriteTokens = u.CacheCreationInputTokens
	}
	// 本协议的 completion_tokens 已含推理，IR 同口径，故只记维度不做扣减。
	if u.CompletionTokensDetails != nil {
		out.ReasoningTokens = u.CompletionTokensDetails.ReasoningTokens
		out.CompletionAudioTokens = u.CompletionTokensDetails.AudioTokens
		out.AcceptedPredictionTokens = u.CompletionTokensDetails.AcceptedPredictionTokens
		out.RejectedPredictionTokens = u.CompletionTokensDetails.RejectedPredictionTokens
		// 输出文本细分：与推理/音频并列的 completion_tokens 子集。
		out.CompletionTextTokens = u.CompletionTokensDetails.TextTokens
	}
	// 本协议的 prompt_tokens 含缓存命中与缓存写入（两者均为子集），而 IR 的
	// InputTokens 定义为不含缓存读写的新鲜输入，故一并减去。漏减 CacheWrite
	// 会在转 Anthropic 时与 cache_creation_input_tokens 双算。上游数字不自洽
	// 时钳到 0，不出负数。
	out.InputTokens -= out.CacheReadTokens + out.CacheWriteTokens
	if out.InputTokens < 0 {
		out.InputTokens = 0
	}
	return out
}

// mergeStreamUsage 吸收 R8-02 的流式 usage 逐字段存在性合并：
//
// 上游常把 usage 拆在多帧给（vLLM/兼容网关前帧给 prompt_tokens、末帧只给
// completion_tokens 或 completion_tokens_details.reasoning_tokens），若整包替换
// d.usage，后帧的零值会把先到字段抹成 0。这里在原始 wire 字段层按「键存在且非 null」
// 覆盖（显式 0 生效、缺席字段保留先到值），再用 convertUsage 重算 InputTokens =
// prompt_tokens - cacheRead - cacheWrite，避免先扣缓存再合并导致的二次扣减或漏减。
func (d *streamDecoder) mergeStreamUsage(u wireUsage, data string) {
	var pres struct {
		Usage map[string]json.RawMessage `json:"usage"`
	}
	_ = json.Unmarshal([]byte(data), &pres)
	m := pres.Usage
	w := &d.usageWire
	// 兜底：极端情况下原始 map 没解出（如 usage 非对象），退化为非零字段合并。
	if m == nil {
		if u.PromptTokens != 0 {
			w.PromptTokens = u.PromptTokens
		}
		if u.CompletionTokens != 0 {
			w.CompletionTokens = u.CompletionTokens
		}
		if u.CacheReadInputTokens != 0 {
			w.CacheReadInputTokens = u.CacheReadInputTokens
		}
		if u.PromptCacheHitTokens != 0 {
			w.PromptCacheHitTokens = u.PromptCacheHitTokens
		}
		if u.CacheWriteTokens != 0 {
			w.CacheWriteTokens = u.CacheWriteTokens
		}
		if u.CacheCreationInputTokens != 0 {
			w.CacheCreationInputTokens = u.CacheCreationInputTokens
		}
		if u.PromptTokensDetails != nil {
			w.PromptTokensDetails = u.PromptTokensDetails
		}
		if u.CompletionTokensDetails != nil {
			w.CompletionTokensDetails = u.CompletionTokensDetails
		}
		out := convertUsage(*w)
		d.usage = &out
		return
	}

	if nonNullUsageField(m, "prompt_tokens") {
		w.PromptTokens = u.PromptTokens
	}
	if nonNullUsageField(m, "completion_tokens") {
		w.CompletionTokens = u.CompletionTokens
	}
	if nonNullUsageField(m, "total_tokens") {
		w.TotalTokens = u.TotalTokens
	} else if nonNullUsageField(m, "completion_tokens") {
		// 显式给了 completion_tokens（含 0）却未给 total_tokens 的帧已权威确定输出，
		// 清掉前帧缓存的旧 total，防止陈旧 total 经差额回退把输出复活。
		w.TotalTokens = 0
	}
	if nonNullUsageField(m, "prompt_cache_hit_tokens") {
		w.PromptCacheHitTokens = u.PromptCacheHitTokens
	}
	if nonNullUsageField(m, "cache_read_input_tokens") {
		w.CacheReadInputTokens = u.CacheReadInputTokens
	}
	if nonNullUsageField(m, "cache_write_tokens") {
		w.CacheWriteTokens = u.CacheWriteTokens
	}
	if nonNullUsageField(m, "cache_creation_tokens") {
		w.CacheCreationTokens = u.CacheCreationTokens
	}
	if nonNullUsageField(m, "cache_creation_input_tokens") {
		w.CacheCreationInputTokens = u.CacheCreationInputTokens
	}
	if pdRaw := nonNullUsageRaw(m, "prompt_tokens_details"); pdRaw != nil && u.PromptTokensDetails != nil {
		var pdMap map[string]json.RawMessage
		if json.Unmarshal(pdRaw, &pdMap) == nil && pdMap != nil {
			if w.PromptTokensDetails == nil {
				w.PromptTokensDetails = &wirePromptDetails{}
			}
			pd := u.PromptTokensDetails
			if nonNullUsageField(pdMap, "cached_tokens") {
				w.PromptTokensDetails.CachedTokens = pd.CachedTokens
				// 嵌套官方位显式给 0 时同步清掉兼容别名，防止 convertUsage 的
				// 别名回落把旧帧的缓存读数复活。
				w.PromptCacheHitTokens = 0
				w.CacheReadInputTokens = 0
			}
			if nonNullUsageField(pdMap, "audio_tokens") {
				w.PromptTokensDetails.AudioTokens = pd.AudioTokens
			}
			if nonNullUsageField(pdMap, "cache_write_tokens") {
				w.PromptTokensDetails.CacheWriteTokens = pd.CacheWriteTokens
				w.CacheWriteTokens = 0
				w.CacheCreationTokens = 0
				w.CacheCreationInputTokens = 0
			}
			if nonNullUsageField(pdMap, "image_tokens") {
				w.PromptTokensDetails.ImageTokens = pd.ImageTokens
			}
			if nonNullUsageField(pdMap, "text_tokens") {
				w.PromptTokensDetails.TextTokens = pd.TextTokens
			}
		}
	}
	if cdRaw := nonNullUsageRaw(m, "completion_tokens_details"); cdRaw != nil && u.CompletionTokensDetails != nil {
		var cdMap map[string]json.RawMessage
		if json.Unmarshal(cdRaw, &cdMap) == nil && cdMap != nil {
			if w.CompletionTokensDetails == nil {
				w.CompletionTokensDetails = &wireCompletionDetails{}
			}
			cd := u.CompletionTokensDetails
			if nonNullUsageField(cdMap, "reasoning_tokens") {
				w.CompletionTokensDetails.ReasoningTokens = cd.ReasoningTokens
			}
			if nonNullUsageField(cdMap, "audio_tokens") {
				w.CompletionTokensDetails.AudioTokens = cd.AudioTokens
			}
			if nonNullUsageField(cdMap, "accepted_prediction_tokens") {
				w.CompletionTokensDetails.AcceptedPredictionTokens = cd.AcceptedPredictionTokens
			}
			if nonNullUsageField(cdMap, "rejected_prediction_tokens") {
				w.CompletionTokensDetails.RejectedPredictionTokens = cd.RejectedPredictionTokens
			}
			if nonNullUsageField(cdMap, "text_tokens") {
				w.CompletionTokensDetails.TextTokens = cd.TextTokens
			}
		}
	}
	out := convertUsage(*w)
	d.usage = &out
}

func nonNullUsageRaw(m map[string]json.RawMessage, key string) json.RawMessage {
	v, ok := m[key]
	if !ok || len(v) == 0 || string(v) == "null" {
		return nil
	}
	return v
}

func nonNullUsageField(m map[string]json.RawMessage, key string) bool {
	return nonNullUsageRaw(m, key) != nil
}

func renderUsage(u ir.Usage) wireUsage {
	// 加回缓存命中与缓存写入：本协议的客户端期望 prompt_tokens 是输入总量
	// （含 cached_tokens 与 cache_write_tokens 子集）。
	prompt := u.InputTokens + u.CacheReadTokens + u.CacheWriteTokens
	out := wireUsage{
		PromptTokens:     prompt,
		CompletionTokens: u.OutputTokens,
		TotalTokens:      prompt + u.OutputTokens,
	}
	if u.CacheReadTokens > 0 || u.PromptAudioTokens > 0 || u.CacheWriteTokens > 0 ||
		u.PromptImageTokens > 0 || u.PromptTextTokens > 0 {
		out.PromptTokensDetails = &wirePromptDetails{
			CachedTokens:     u.CacheReadTokens,
			AudioTokens:      u.PromptAudioTokens,
			CacheWriteTokens: u.CacheWriteTokens,
			ImageTokens:      u.PromptImageTokens,
			TextTokens:       u.PromptTextTokens,
		}
	}
	// 缓存写入量两处都写：官方嵌套位（prompt_tokens_details.cache_write_tokens，
	// 上面已随明细对象给出）供 OpenAI SDK 客户端读取，顶层别名供只认别名的
	// 兼容层客户端读取，二者同值，避免回归。
	if u.CacheWriteTokens > 0 {
		out.CacheWriteTokens = u.CacheWriteTokens
	}
	// 本协议表达得了推理维度，如实写出，让客户端看得见推理占比。
	// 音频、预测加速与输出文本明细同为输出侧细分，有值就一并带出。
	if u.ReasoningTokens > 0 || u.CompletionAudioTokens > 0 ||
		u.AcceptedPredictionTokens > 0 || u.RejectedPredictionTokens > 0 ||
		u.CompletionTextTokens > 0 {
		out.CompletionTokensDetails = &wireCompletionDetails{
			ReasoningTokens:          u.ReasoningTokens,
			AudioTokens:              u.CompletionAudioTokens,
			AcceptedPredictionTokens: u.AcceptedPredictionTokens,
			RejectedPredictionTokens: u.RejectedPredictionTokens,
			TextTokens:               u.CompletionTextTokens,
		}
	}
	return out
}

func convertFinishReason(s string) ir.StopReason {
	switch s {
	case "stop":
		return ir.StopEndTurn
	case "length":
		return ir.StopMaxTokens
	case "tool_calls", "function_call":
		return ir.StopToolUse
	case "content_filter":
		return ir.StopContentFilter
	case "":
		// 上游没给：留空由聚合层兜底，不能当成被拦截。
		return ""
	default:
		// 未识别的取值按安全侧兜底：把被拦截的回答当正常结束，
		// 客户端会照着不完整的内容继续往下走。
		return ir.StopContentFilter
	}
}

// renderFinishReason 是反向映射。stop_sequence 在本协议里没有单独取值，
// 归到 stop：客户端从 stop 也能正确判断回合结束。
func renderFinishReason(s ir.StopReason) string {
	switch s {
	case ir.StopMaxTokens, ir.StopContextWindow, ir.StopMaxMessages, ir.StopSteered, ir.StopIncomplete:
		// context_window 是输入占满窗口挤断输出，max_messages 是消息数上限，
		// steered 是用户中途转向截断，本协议都没有对应值。取 length 而非
		// stop：都表示输出不完整，客户端至少不会把半截结果当成最终答案
		//（stop 会）。真正的语义无法保留，由 DescribeResponseStopReasonLoss 报折叠注记。
		return "length"
	case ir.StopToolUse:
		return "tool_calls"
	case ir.StopContentFilter:
		return "content_filter"
	case ir.StopEndTurn, ir.StopStopSequence, ir.StopCompaction, ir.StopPauseTurn, "":
		// pause_turn 是服务端工具暂停待续跑：若映成 length，客户端会抬输出预算
		// 重发而非把已收到的回合原样续提；Vercel/Bifrost 同口径映 stop（普通回合
		// 边界），跨族语义丢失由 DescribeResponseStopReasonLoss 折叠注记说明。
		return "stop"
	default:
		// 认不出的 IR 取值不能一律说成正常结束：宁可让客户端知道
		// 这次终止有异常，也不要它照着可能残缺的内容继续。
		return "content_filter"
	}
}
