package responses

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// streamDecoder 把 response.* 帧序列解成 IR 事件。
//
// 本协议用 (output_index, content_index) 两级序号定位增量，而 IR 只有一级
// 块索引，所以这里维护一张映射表，按两级序号首次出现的顺序分配块索引。
// 不能直接拿 output_index 当块索引：它在同一条目内多 part 时会重复，
// 且本协议不保证连续（内建工具条目会占号）。
type streamDecoder struct {
	started bool
	done    bool
	// irHalted / errEmitted 实现 EvError 外部输出锁；与业务终态锁 done 分离，
	// 使裸 error 之后仍能吸收 response.failed 的内部详情而不重复输出 IR。
	irHalted        bool
	errEmitted      bool
	sawBusinessStop bool
	terminal        ir.TerminalInfo
	// open 是仍开着的块，按分配顺序排列。用切片而非 map 是因为
	// 闭合要按开启顺序，且 itemDone 要按键前缀成批查找。
	open []slot
	next int

	// stopReason 与 usage 只在 completed/incomplete 帧出现，
	// 到那时一并发出一帧 message_delta。
	stopReason ir.StopReason
	// serviceTier 是上游回的执行档位，created 与 completed 两帧都可能带。
	serviceTier string
	usage       *ir.Usage
	// refused 记录流里出现过拒答 part。
	//
	// 必须在流里记而不是只看收尾帧：收尾帧的 response 对象可能不带
	// 完整 output（上游实现不一），那时只有中途的 part 帧见过拒答。
	refused bool
	// sawToolCall 记录流里实际开过工具块（function_call / custom_tool_call）。
	// 与 refused 同理：有的上游 response.completed 不带完整 output，
	// 但工具块已经下发给客户端，stop_reason 必须报 tool_use 而非 end_turn。
	sawToolCall bool
	// notes 记录改写说明，走响应侧诊断通道。
	notes []string
	// closed 是已闭合块的槽位键。part 级 done 帧可能在块闭合后才到
	// （迟到的终态帧），那时回补会把内容追加到已定稿的条目上。
	closed       map[string]struct{}
	closedItemID map[int]string
	// itemDoneSeen 记录已处理过 response.output_item.done 的 output_index：
	// response.completed.output 快照只回补从未收到过 item.done 的条目，
	// 避免对已有 done 的条目重复走一遍终态计数与闭合。
	itemDoneSeen map[int]bool
	// sawError 记录流里已经交出过错误。上游的真实序列是
	// error → response.failed（sub2api 夹具可证），错误详情只在裸 error
	// 帧里；failed 帧再补一份空壳错误会让客户端看到两次报错。
	// 反过来，见过错误后即使上游继续发 completed 也不能伪装成正常结束。
	sawError bool
	// 工具调用状态：pendingCalls 攒 output_item.added 之前到达的早到入参帧；
	// itemIDOutput 是 item_id → output_index 二级索引；callRawID / callItemID
	// 记已开块的原始 call_id 与条目 id，供 done 帧核对身份、拒收冲突后缀。
	pendingCalls map[string]*pendingCall
	// toolArgBase / toolArgReplay 跟踪开块时由 added/pending 合并下发的初始入参前缀
	// 及其后增量流的重放字节：非规范上游在 added.arguments 给初值又让 delta 从头重放时，
	// 已下发的初值不得被 delta 再拼一遍。
	toolArgBase   map[string]string
	toolArgReplay map[string]string
	unnamedTools  map[string]unnamedTool
	itemIDOutput  map[string]int
	callRawID     map[string]string
	callItemID    map[string]string
	// hostedItems 是本变换没有映射、整项丢弃的托管输出项数
	//（web_search_call 之类）。只在收尾时生成一条注记：数字要的是整流
	// 的结论，逐帧生成会让每帧数字不同、去重挡不住。
	hostedItems int
	// droppedProgress 被忽略的托管调用进度帧数（*_call.* 的
	// in_progress/searching/completed、partial_image、mcp_call_arguments 与
	// code_interpreter 的增量等）：终态内容随 output_item.done 完整到达，
	// 进度帧本身没有 IR 事件对应物，同族转发也只能丢——计数经 Notes()
	// 报出，不再静默。累计口径与 hostedItems 相同。
	droppedProgress int
	// droppedUnknown 本仓不认识的事件型计数（上游新增事件、畸形 type 等）：
	// 与进度帧分账——前者是「已知但无对应物的过程信号」，这里是「解码器
	// 连语义都不知道的帧」，混在一起会让上游新能力静默蒸发看不出来。
	droppedUnknown int
	// droppedMsgParts 是 message 条目里本变换没有映射的 content part 数
	// （如音频输出 part）：非流式路径把未知 part 留成 opaque 块同族往返，
	// 流式此前直接静默丢掉，客户端连「有个 part 没了」都看不到。计数经
	// Notes() 报出。与 droppedUnknown 分账——那是「不认识的帧型」，这里是
	// 「认识的帧、不认识的 part 种类」。
	droppedMsgParts int
	// droppedLogprobs 携带 logprobs 的 output_text part 数：逐 token 概率
	// 没有 IR 槽位，计数经 Notes() 报出。
	droppedLogprobs int
	// droppedCacheWriteTTL 携带缓存写入 TTL 档位细分（cache_write_tokens_details
	// 的 ttl_30m_tokens/ttl_12h_tokens）的用量帧数：IR 的 TTL 槽位是 Anthropic
	// 5m/1h 档，装不下 OpenAI 30m/12h 档，总量经 CacheWriteTokens 已保留、
	// 档位归因丢失，计数经 Notes() 报出（与 LogProbsDropNote 同款处置）。
	droppedCacheWriteTTL int
	// droppedNonURLCites 是解码时跳过的「非 url_citation」标注数
	//（file_citation / container_file_citation / file_path）：来源身份是文件/
	// 容器下标而非 URL，IR.Citation 装不下。增量帧与终态快照两条路径都经
	// decodeAnnotations 过滤，此前静默丢弃；计数经 Notes() 报出。与编码侧的
	// CitationDropNote 分账（那是出站渲染不下，这是入站进不了 IR）。
	droppedNonURLCites int
	// droppedPhases 是上游 output message 条目携带的 phase（commentary|
	// final_answer）计数：IR 响应模型扁平无消息级槽位，解码即丢，经 Notes()
	// 报出。只在 output_item.done 终态帧计一次（与 completeItemParts 处理
	// message 正文同一处），避免 added/done 两帧重复计数。
	droppedPhases int
	// droppedItemStatuses 是上游 output 条目携带的**未完成** status
	// （in_progress|incomplete）计数：官方 message/function_call 条目的 status
	// 为必填，标记该条目自身是否被截断。IR 无条目级状态槽位，且同族编码器把每个
	// 条目一律改写成 completed，解码即丢（并改写）。只在 output_item.done 终态帧、
	// 且 status 非空非 completed 时计一次——completed 是常态且被如实改写回
	// completed，无丢失，计入会对每条正常条目误报。经 Notes() 报出。
	droppedItemStatuses int
	// paramEchoDropped 标记 response 对象携带了**非默认**的请求旋钮回显
	// （tool_choice / parallel_tool_calls / text / truncation 偏离协议默认）：
	// IR 无回显槽位，出站必填补齐写默认（tool_choice:"auto" /
	// parallel_tool_calls:true）或整体缺席（text/truncation），非默认回显被
	// 静默改写/丢弃。单流即单响应，created/in_progress/completed 多帧重复携带
	// 全量 response 对象，用 bool 跨帧去重只计一次，经 Notes() 报出
	// （ResponseParamEchoDropNote）。默认回显是 ubiquitous 结构回声不计
	// （判据见 responseParamEchoPayload）。
	paramEchoDropped bool
	// inputTransformationsDropped 记 response.input_transformations 回执里被扣留
	// 的输入推理项数：IR 无槽位，探测真载荷（非空数组）后经 Notes() 报出
	// （InputTransformationsDropNote）。单流即单响应，created/in_progress/completed
	// 多帧重复携带全量 response 对象，跨帧去重只记首次非空数组的条数（0=未见过）。
	inputTransformationsDropped int
	// toolUsageDropped 记 response.tool_usage 托管工具用量回执：IR 无槽位，探测真载荷
	// （含 image_gen/web_search 子对象的对象）后经 Notes() 报出（ToolUsageDropNote）。
	// 单流即单响应，created/in_progress/completed 多帧重复携带全量 response 对象，
	// 跨帧去重只记首次真载荷（0=未见过，1=已记）。
	toolUsageDropped int
	// mergedSummary 携带 summary_index>0 的 reasoning 帧数：IR 的一个
	// thinking 块承载全部段落，多段 part 并入同一块，正文不丢但 part
	// 边界与 summary_index 寻址变形，计数经 Notes() 报出。
	mergedSummary int
	// summaryDelivered 按 reasoning 块键与 summary_index 记录已发出的各段正文前缀。
	// 多段摘要共享一个 IR thinking 块，done 帧的 text 却只对应本段：回补必须
	// 对照本段已发前缀而不是整块累计正文，否则后段 done-only 或部分 delta 丢失。
	summaryDelivered map[string]map[int]string
	// droppedBadFrames 外层 JSON 都解不开的坏帧计数：结构损坏而非内容损坏，
	// 跳过续流（SSE 以事件边界自同步，坏一帧不污染后续帧），经 Notes() 报出。
	// 与 droppedUnknown 分账——那是「认识帧但类型不认识」，这是「帧根本解不开」。
	droppedBadFrames int
	// contentChannel 记「这个 reasoning 块的正文来自 content 通道
	// （reasoning_text，模型内部推理原文）而非 summary 通道
	// （reasoning_summary_text，给用户看的摘要）」。非流式路径用
	// Thinking.ContentChannel 标记并原样回吐；流式的事件模型没有这个槽位——
	// 增量帧不带通道标记，编码端一律渲染成 summary 通道，于是同族流式往返把
	// content 通道的推理塌缩进 summary：正文保留、通道语义丢失。按块键去重
	// （同一块的 delta/done/itemDone 多帧只计一次），经 Notes() 报出。
	contentChannel map[string]struct{}
	// seenCites 记录每个正文槽位已实际发出的引用键，用于去掉
	// annotation.added、content_part.done 与 output_item.done 三条来源之间
	// 的重复回补（判等口径同 ir.DedupeCitations）。
	seenCites map[string]map[citeSeenKey]struct{}
}

type citeSeenKey struct {
	raw, url   string
	start, end int
}

// slot 把「两级序号构成的键」绑到分配给它的 IR 块索引。
type slot struct {
	key   string
	index int
	// text 是已发出的正文/思考前缀。done 帧携带的是完整终态而不是新一份
	// 内容，回补判据要靠这份账：只补尚未发出的后缀。
	text string
	// sig 记住这个块已经拿到过的推理签名。多数上游只在 output_item.done 上
	// 挂 encrypted_content，少数在 added 上就给；两处都给时不能都发——聚合器
	// 对签名增量是累加的，第二条会把两份密文拼成一段无法解密的垃圾。
	sig string
}

func newStreamDecoder() *streamDecoder {
	return &streamDecoder{closed: map[string]struct{}{},
		pendingCalls: map[string]*pendingCall{}, itemIDOutput: map[string]int{},
		callRawID: map[string]string{}, callItemID: map[string]string{},
		contentChannel: map[string]struct{}{}, itemDoneSeen: map[int]bool{}}
}

// Notes 实现 codec.StreamNotes。
func (d *streamDecoder) Notes() []string {
	notes := d.notes
	if d.hostedItems > 0 {
		notes = append(notes, codec.HostedOutputItemsNote(d.hostedItems))
		d.hostedItems = 0
	}
	if d.droppedProgress > 0 {
		notes = append(notes, fmt.Sprintf(
			"ignored %d hosted-call progress frame(s): terminal content still arrives with each item's done frame, only the progress signal itself has no counterpart in this conversion", d.droppedProgress))
		d.droppedProgress = 0
	}
	if d.droppedUnknown > 0 {
		notes = append(notes, fmt.Sprintf(
			"ignored %d stream event(s) of a type this decoder does not know: the upstream sent event types outside the documented set, their payload was dropped because no mapping exists", d.droppedUnknown))
		d.droppedUnknown = 0
	}
	if d.droppedMsgParts > 0 {
		notes = append(notes, codec.DroppedStreamContentPartsNote(d.droppedMsgParts))
		d.droppedMsgParts = 0
	}
	if d.droppedLogprobs > 0 {
		notes = append(notes, codec.LogProbsDropNote(d.droppedLogprobs))
		d.droppedLogprobs = 0
	}
	if d.droppedCacheWriteTTL > 0 {
		notes = append(notes, cacheWriteTTLDetailsDropNote(d.droppedCacheWriteTTL))
		d.droppedCacheWriteTTL = 0
	}
	if d.droppedNonURLCites > 0 {
		notes = append(notes, codec.NonURLCitationDropNote(d.droppedNonURLCites))
		d.droppedNonURLCites = 0
	}
	if d.droppedPhases > 0 {
		notes = append(notes, codec.ResponsePhaseDropNote(d.droppedPhases))
		d.droppedPhases = 0
	}
	if d.droppedItemStatuses > 0 {
		notes = append(notes, codec.ResponseItemStatusDropNote(d.droppedItemStatuses))
		d.droppedItemStatuses = 0
	}
	if d.paramEchoDropped {
		notes = append(notes, codec.ResponseParamEchoDropNote(1))
		d.paramEchoDropped = false
	}
	if d.inputTransformationsDropped > 0 {
		notes = append(notes, codec.InputTransformationsDropNote(d.inputTransformationsDropped))
		d.inputTransformationsDropped = 0
	}
	if d.toolUsageDropped > 0 {
		notes = append(notes, codec.ToolUsageDropNote(d.toolUsageDropped))
		d.toolUsageDropped = 0
	}
	if d.mergedSummary > 0 {
		notes = append(notes, codec.ResponseMergedSummaryNote(d.mergedSummary))
		d.mergedSummary = 0
	}
	if d.droppedBadFrames > 0 {
		notes = append(notes, codec.BadFrameSkipNote(d.droppedBadFrames))
		d.droppedBadFrames = 0
	}
	if n := len(d.contentChannel); n > 0 {
		notes = append(notes, codec.ContentChannelStreamNote(n))
		d.contentChannel = map[string]struct{}{}
	}
	return codec.DedupeNotes(notes)
}

func (d *streamDecoder) Feed(event, data string) ([]ir.Event, error) {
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

// isProgressEvent 已知但无 IR 对应物的进度信号：response.queued、
// 托管调用的生命周期帧（*_call.in_progress/searching/completed 等）与它们的
// 增量帧（mcp_call_arguments.*、code_interpreter_call_code.*）、
// mcp_list_tools.* 与 partial_image。终态内容都随 output_item.done 到达。
// response.created/in_progress 不在此列：本仓拿它们兜底开启消息。
func isProgressEvent(typ string) bool {
	if typ == "response.queued" {
		return true
	}
	return strings.Contains(typ, "_call.") || strings.Contains(typ, "_call_") ||
		strings.Contains(typ, "_list_tools.")
}

func (d *streamDecoder) feedOne(event, data string) ([]ir.Event, error) {
	if strings.TrimSpace(data) == "" {
		return nil, nil
	}
	var ev wireStreamEvent
	if err := json.Unmarshal([]byte(data), &ev); err != nil {
		if json.Valid([]byte(data)) {
			if norm, ok := codec.NormalizeStreamErrorJSON([]byte(data), []string{"message", "param"}, []string{"message", "param"}, false); ok {
				var ev2 wireStreamEvent
				if json.Unmarshal(norm, &ev2) == nil &&
					(ev2.Type == evError || ev2.Type == evFailed || event == evError || event == evFailed) {
					ev = ev2
					goto decoded
				}
			}
		}
		// 帧外层解不开：交 ClassifyBadFrame 按「有没有完整文档已解出来」分类——
		// 纯垃圾帧包裹 ErrSkipFrame（Feed 计数跳过续流），残缺多文档行返回内容
		// 损坏错误（fail-fast，除非 FeedWithSplit 能干净拆开）。
		return nil, codec.ClassifyBadFrame(err, data)
	}
decoded:
	// event 行缺失或写的是 SSE 规范默认类型 message（二者在 SSE 规范里等价）时，
	// 以 data 内的 type 为准；本协议事件类型集合不含字面 "message"。
	kind := event
	if kind == "" || kind == "message" {
		kind = ev.Type
	}
	if d.irHalted {
		if kind == evFailed {
			d.absorbFailed(ev)
		}
		return nil, nil
	}
	// response.completed / failed 已发出终态（或错误），此后上游迟到帧一律封口忽略，
	// 与 Anthropic 解码器 message_stop 后 d.stopped 守卫同契约。
	if d.done {
		return nil, nil
	}

	switch kind {
	case evCreated, evInProgress:
		return d.start(ev), nil

	case evOutputItemAdded:
		return d.itemAdded(ev)

	case evContentPartAdded:
		// message 条目的 part：文本块在这里开启。函数调用与推理条目
		// 不发这个帧，它们在 output_item.added 时就已开块。
		if ev.Part == nil {
			return nil, nil
		}
		switch ev.Part.Type {
		case partOutputText, partRefusal:
			kind := ir.BlockText
			poi := d.callOutputIndex(ev)
			pkey := partKey(poi, ev.ContentIndex)
			if d.lateClosedPart(pkey, poi, ev.ItemID) {
				return d.start(ev), nil
			}
			if ev.Part.Type == partRefusal {
				// 拒绝正文自成一块：并入文本块会让客户端把拒绝渲染成
				// 普通回答，只凭终止原因无法区分。
				d.refused = true
				kind = ir.BlockRefusal
			}
			idx, opened := d.slot(pkey, kind)
			out := d.start(ev)
			out = append(out, opened...)
			// part 开启帧可能已带完整文本（非增量实现），带了就当一次 delta 发出。
			if text := partText(ev.Part); text != "" {
				d.accText(idx, text)
				out = append(out, ir.Event{Type: ir.EvTextDelta, Index: idx, Text: text})
			}
			return out, nil
		default:
			// 非文本/拒绝的 part 种类（如音频输出）：本变换没有映射，此前静默
			// 丢弃。计数经 Notes() 报出——非流式同情形会留成 opaque 块，流式
			// 不能连「丢了个 part」都不说。空 type 不计（那是缺字段而非未知种类）。
			if ev.Part.Type != "" {
				d.droppedMsgParts++
			}
			return nil, nil
		}

	case evOutputTextDelta, evRefusalDelta:
		toi := d.callOutputIndex(ev)
		tkey := partKey(toi, ev.ContentIndex)
		if d.lateClosedPart(tkey, toi, ev.ItemID) {
			return d.start(ev), nil
		}
		bt := ir.BlockText
		if kind == evRefusalDelta || ev.Type == evRefusalDelta {
			// part 开启帧可能整个缺席（上游只发 delta），所以两处都要记。
			// kind 已兼容 SSE event 头，data 里省略 type 时也须判对。
			d.refused = true
			bt = ir.BlockRefusal
		}
		idx, opened := d.slot(tkey, bt)
		out := append(d.start(ev), opened...)
		d.accText(idx, ev.Delta)
		return append(out, ir.Event{Type: ir.EvTextDelta, Index: idx, Text: ev.Delta}), nil

	case evOutputTextAnnotationAdded:
		// 标注增量帧。此前它与 output_text.delta 并成一个 case，而它没有
		// delta 字段，整帧被静默丢掉——web 搜索回答的来源标注全部消失。
		//
		// 只挂到已存在的 part 槽位（lookup 不分配）：标注到达时正文必然
		// 已开启，没开说明序号对不上，为一个不存在的 part 分配块索引
		// 会让客户端多出一个空文本块。
		cs, dropped := decodeAnnotations([]annotation{*orEmptyAnnotation(ev.Annotation)})
		// 计数要在早返回前记：非 url_citation 标注解出空 cs，恰好走下面
		// len==0 分支返回，放到后面这类丢弃就漏计了。
		d.droppedNonURLCites += dropped
		if len(cs) == 0 {
			return nil, nil
		}
		key := partKey(d.callOutputIndex(ev), ev.ContentIndex)
		idx, ok := d.lookup(key)
		if !ok {
			return nil, nil
		}
		cs = d.freshCitations(key, cs)
		if len(cs) == 0 {
			return nil, nil
		}
		return []ir.Event{{Type: ir.EvCitation, Index: idx, Citations: cs}}, nil

	case evFunctionArgsDelta:
		return d.routeToolDelta(ev, ev.Delta, false, false), nil

	case evFunctionArgsDone:
		return d.routeToolDelta(ev, ev.Arguments, true, false), nil

	case evCustomToolInputDelta:
		return d.routeToolDelta(ev, ev.Delta, false, true), nil

	case evCustomToolInputDone:
		return d.routeToolDelta(ev, ev.Input, true, true), nil

	case evReasoningSummaryText, evReasoningTextDelta:
		roi := d.callOutputIndex(ev)
		rkey := reasoningKey(roi)
		if d.lateClosedPart(rkey, roi, ev.ItemID) {
			return d.start(ev), nil
		}
		// 推理摘要按 summary_index 分段，各段是同一块的续写：
		// IR 的一个 thinking 块承载全部段落，段间不需要边界。
		// summary_index>0 的段并进了第一段：正文保留但 part 边界变形，计数报出。
		if kind == evReasoningSummaryText && ev.SummaryIndex > 0 {
			d.mergedSummary++
		}
		if kind == evReasoningTextDelta {
			// content 通道增量：本块正文是 reasoning_text 而非摘要，记一次。
			d.contentChannel[rkey] = struct{}{}
		}
		idx, opened := d.slot(rkey, ir.BlockThinking)
		out := append(d.start(ev), opened...)
		d.accText(idx, ev.Delta)
		if kind == evReasoningSummaryText {
			d.recordSummaryPartText(rkey, ev.SummaryIndex, ev.Delta)
		}
		return append(out, ir.Event{Type: ir.EvThinkingDelta, Index: idx, Text: ev.Delta}), nil

	case evOutputItemDone:
		return d.itemDone(ev), nil

	case evOutputTextDone:
		// 完整终态在这一帧。此前整个事件落到 default 被丢掉，只发终态
		// 不发增量的 done-only 上游整段正文一个字都到不了客户端。
		return append(d.start(ev), d.backfill(partKey(d.callOutputIndex(ev), ev.ContentIndex), ir.BlockText,
			ev.Text, ir.EvTextDelta)...), nil

	case evRefusalDone:
		// 终态帧携带完整拒绝正文：done-only 上游全靠这一帧。块型与
		// delta 路径一致（refusal 独立块），backfill 只补缺失后缀。
		if ev.Refusal != "" {
			d.refused = true
		}
		return append(d.start(ev), d.backfill(partKey(d.callOutputIndex(ev), ev.ContentIndex), ir.BlockRefusal,
			ev.Refusal, ir.EvTextDelta)...), nil

	case evContentPartDone:
		// part 级终态同样可能带着完整正文：网关漏发 output_text.done 时
		// 它是唯一来源。块闭合仍统一在 output_item.done 做，
		// 在这里也闭合会产出重复的 block_stop。
		if ev.Part == nil {
			return nil, nil
		}
		switch ev.Part.Type {
		case partOutputText, partRefusal, "":
			kind := ir.BlockText
			if ev.Part.Type == partRefusal {
				d.refused = true
				kind = ir.BlockRefusal
			}
			key := partKey(d.callOutputIndex(ev), ev.ContentIndex)
			out := append(d.start(ev), d.backfill(key, kind, partText(ev.Part), ir.EvTextDelta)...)
			return append(out, d.doneCitations(key, ev.Part)...), nil
		}
		return nil, nil

	case evReasoningSummaryTextDone, evReasoningTextDone:
		// 不在这里关块：encrypted_content 要到 output_item.done 才给，
		// 提前关会丢签名（判据同 donesignature_test）。
		if kind == evReasoningSummaryTextDone && ev.SummaryIndex > 0 {
			d.mergedSummary++
		}
		rkey := reasoningKey(d.callOutputIndex(ev))
		if kind == evReasoningTextDone {
			d.contentChannel[rkey] = struct{}{}
			return append(d.start(ev), d.backfill(rkey, ir.BlockThinking, ev.Text, ir.EvThinkingDelta)...), nil
		}
		return append(d.start(ev), d.backfillSummaryPart(rkey, ev.SummaryIndex, ev.Text)...), nil

	case evReasoningSummaryPartDone:
		// 有的网关只发这一帧推理终态。
		if ev.Part == nil {
			return nil, nil
		}
		if ev.SummaryIndex > 0 {
			d.mergedSummary++
		}
		return append(d.start(ev), d.backfillSummaryPart(reasoningKey(d.callOutputIndex(ev)),
			ev.SummaryIndex, ev.Part.Text)...), nil

	case evCompleted, evIncomplete, evFailed:
		return d.complete(ev), nil

	case evError:
		// 裸 error 立即对外交一次 EvError 并锁死 IR 输出（irHalted），
		// 但不置 done：后续 response.failed 仍可经 absorbFailed 合并内部详情。
		if d.sawError || d.done {
			return nil, nil
		}
		d.sawError = true
		d.terminal.State = ir.TerminalFailed
		return d.emitErrorOnce(streamError(ev, "upstream stream error")), nil

	case evReasoningSummaryPartAdded:
		// 推理摘要 part 边界标记：正文随 reasoning_summary_part.done 回补，
		// 本帧没有要转的内容。它是官方事件，计 unknown 会把正常形状报成
		// 上游乱发，归进度帧账。
		d.droppedProgress++
		return nil, nil

	default:
		// response.queued 与托管调用的进度事件（*_call.* 的
		// in_progress/searching/completed、partial_image、mcp_call_arguments
		// 与 code_interpreter_call_code 的增量）没有 IR 事件对应物：终态
		// 内容随 done 帧完整到达，进度帧只是过程信号。忽略但分类计数——
		// 同族转发丢帧与遇到本仓不认识的新事件型，都经 Notes() 报出。
		if isProgressEvent(kind) {
			d.droppedProgress++
		} else {
			d.droppedUnknown++
		}
		return nil, nil
	}
}

func (d *streamDecoder) start(ev wireStreamEvent) []ir.Event {
	if d.started {
		return nil
	}
	d.started = true
	out := ir.Event{Type: ir.EvMessageStart}
	if ev.Response != nil {
		out.MessageID = ev.Response.ID
		out.Model = ev.Response.Model
		out.ServiceTier = ev.Response.ServiceTier
		out.Created = ev.Response.CreatedAt
		d.serviceTier = ev.Response.ServiceTier
		// 非默认请求旋钮回显：created/in_progress 帧也可能携带，与 complete()
		// 同判据，bool 跨帧去重只计一次。
		if responseParamEchoPayload(ev.Response) {
			d.paramEchoDropped = true
		}
		// 输入推理项处置回执：created/in_progress 帧也可能携带，与 complete()
		// 同判据，跨帧去重只记首次非空数组的条数。
		if n := inputTransformationsPayload(ev.Response.InputTransformations); n > 0 && d.inputTransformationsDropped == 0 {
			d.inputTransformationsDropped = n
		}
		// 托管工具用量回执：created/in_progress 帧也可能携带，与 complete()
		// 同判据，跨帧去重只记首次真载荷。
		if toolUsagePayload(ev.Response.ToolUsage) && d.toolUsageDropped == 0 {
			d.toolUsageDropped = 1
		}
	}
	return []ir.Event{out}
}

// itemAdded 处理条目开启。函数调用必须在这里开块：id 与 name 只在这一帧出现，
// 后续的 arguments 增量帧不带它们。
func (d *streamDecoder) itemAdded(ev wireStreamEvent) ([]ir.Event, error) {
	out := d.start(ev)
	if ev.Item == nil {
		return out, nil
	}
	// message / reasoning 也登记 item_id → output_index 二级索引，与工具一致：
	// 后续 part/reasoning 增量若 output_index 漂移或省略，仍归回原条目槽。
	if ev.Item.ID != "" && (ev.Item.Type == itemMessage || ev.Item.Type == itemReasoning) {
		d.itemIDOutput[ev.Item.ID] = ev.OutputIndex
	}
	switch ev.Item.Type {
	case itemFunctionCall:
		return d.addToolCallItem(out, ev, false), nil
	case itemCustomToolCall:
		return d.addToolCallItem(out, ev, true), nil
	case itemReasoning:
		key := reasoningKey(ev.OutputIndex)
		if _, exists := d.lookup(key); exists {
			return out, nil
		}
		idx := d.allocate(key)
		block := ir.Block{Type: ir.BlockThinking, Thinking: &ir.Thinking{SignatureFrom: Name, ItemID: ev.Item.ID}}
		if ev.Item.EncryptedContent != "" {
			block.Thinking.Signature = ev.Item.EncryptedContent
			d.rememberSig(key, ev.Item.EncryptedContent)
		}
		return append(out, ir.Event{Type: ir.EvBlockStart, Index: idx, Block: &block}), nil
	default:
		// message 条目的块在 content_part.added 才开：一个条目可能有多个 part，
		// 每个 part 是独立的 IR 块。
		return out, nil
	}
}

// itemDone 闭合该条目下的全部块。
func (d *streamDecoder) itemDone(ev wireStreamEvent) []ir.Event {
	oi := d.callOutputIndex(ev)
	if d.itemDoneSeen == nil {
		d.itemDoneSeen = map[int]bool{}
	}
	d.itemDoneSeen[oi] = true
	if ev.Item != nil && ev.Item.ID != "" {
		if d.closedItemID == nil {
			d.closedItemID = map[int]string{}
		}
		d.closedItemID[oi] = ev.Item.ID
	}
	prefix := fmt.Sprintf("%d:", oi)
	reasoning := reasoningKey(oi)
	out := d.start(ev)
	if ev.Item != nil {
		// 条目级 status 未完成标记（in_progress/incomplete）没有 IR 槽位，且同族
		// 编码器把每个条目一律改写成 completed：探测计数、经 Notes() 报出。对所有
		// 条目类型生效（message/function_call/reasoning 的 status 官方都是必填），
		// 故放在 switch 之前；只在 done 终态帧计一次，completed 常态不计。
		if ev.Item.Status != "" && ev.Item.Status != "completed" {
			d.droppedItemStatuses++
		}
		switch ev.Item.Type {
		case itemMessage:
			// done-only 上游的整条正文只在 item.content 里，前面一帧增量都没有。
			out = append(out, d.completeItemParts(oi, ev.Item.Content)...)
			// phase 是上游给该 output message 的阶段标记（commentary|final_answer）：
			// IR 响应模型扁平无消息级槽位，解码即丢，计数经 Notes() 报出。只在
			// done 终态帧计一次（added 帧的 message 走 default 不处理，且 phase 以
			// 终态为准），与 completeItemParts 处理正文同一处，避免重复计数。
			if ev.Item.Phase != "" {
				d.droppedPhases++
			}
		case itemFunctionCall:
			out = d.finishToolCallItem(out, ev, false)
		case itemCustomToolCall:
			out = d.finishToolCallItem(out, ev, true)
		case itemReasoning:
			// 摘要快照只在 item.done 里：有的网关不发任何 reasoning_* 终止帧。
			// 回补必须排在下面的签名增量之前，思考正文才不会落到签名后面。
			// summary 为空时正文在 content 数组（reasoning_text），双路径兜底。
			text := joinSummary(ev.Item.Summary)
			if text == "" {
				text = decodeReasoningContent(ev.Item.Content)
				if text != "" {
					// 正文只在 content 数组（reasoning_text）里：content 通道，记一次。
					d.contentChannel[reasoning] = struct{}{}
				}
			}
			out = append(out, d.backfill(reasoning, ir.BlockThinking,
				text, ir.EvThinkingDelta)...)
		default:
			// 托管输出项（web_search_call / file_search_call 等）与未来的
			// 新条目类型：本变换没有映射，整项不可见。在 done 帧计数（每个
			// 条目恒有一次 done，added 可能缺席），Notes() 收尾时报出——
			// 静默丢掉会让客户端对不上「付了托管执行的钱却看不到产出」。
			if ev.Item.Type != "" {
				d.hostedItems++
			}
		}
	}
	for _, s := range d.open {
		if !strings.HasPrefix(s.key, prefix) {
			continue
		}
		// 签名排在闭块之前：之后到的签名增量聚合器不收（那个块已经不在
		// open 列里），会静默丢掉。
		if s.key == reasoning && ev.Item != nil && ev.Item.EncryptedContent != "" {
			switch {
			case s.sig == "":
				out = append(out, ir.Event{Type: ir.EvSigDelta, Index: s.index,
					Text: ev.Item.EncryptedContent, SignatureFrom: Name})
			case s.sig != ev.Item.EncryptedContent:
				// 两帧给了不同的密文。不发第二条（会拼成垃圾）也不静默取一份：
				// 这种形态说明上游行为超出预期，运维得看见它。
				d.notes = append(d.notes,
					"upstream gave two different reasoning signatures for "+
						"the same item; kept the first one")
			}
		}
		out = append(out, ir.Event{Type: ir.EvBlockStop, Index: s.index})
	}
	d.forget(prefix)
	if _, pendingName := d.unnamedTools[callKey(oi)]; pendingName {
		// 条目 done 仍未给出工具名：允许稍后 response.completed.output 快照继续补名。
		delete(d.closed, callKey(oi))
	}
	return out
}

// rememberSig 记下某个块已经拿到的签名，供 itemDone 判是否需要补发。
func (d *streamDecoder) rememberSig(key, sig string) {
	for i := range d.open {
		if d.open[i].key == key {
			d.open[i].sig = sig
			return
		}
	}
}

// complete 收尾：completed/incomplete 闭合残留块并发真实终止原因；
// response.failed 以及内嵌 failed/cancelled 状态或非空 error 的终态帧只发一次
// EvError，绝不补发正常 message_delta/message_stop（与非流式判据一致）。
func (d *streamDecoder) complete(ev wireStreamEvent) []ir.Event {
	if d.done {
		return nil
	}
	innerFailed := ev.Response != nil &&
		(ev.Response.Status == "failed" || ev.Response.Status == "cancelled" || wireErrorPresent(ev.Response.Error))
	if ev.Type == evFailed || innerFailed {
		d.done = true
		d.sawBusinessStop = true
		d.terminal.SawTerminalSignal = true
		d.terminal.State = ir.TerminalFailed
		d.sawError = true
		if ev.Response != nil && ev.Response.Usage != nil {
			u := convertUsage(*ev.Response.Usage)
			d.usage = &u
			if cacheWriteTTLDetailsGiven(*ev.Response.Usage) {
				d.droppedCacheWriteTTL++
			}
		}
		d.terminal.Usage = d.usage
		if ev.Type != evFailed {
			// completed/incomplete 外壳包着失败状态或错误体：按非流式
			// DecodeResponseLossy 同口径归类，不用帧外层空字段覆盖内嵌错误。
			if wireErrorPresent(ev.Response.Error) {
				return d.emitErrorOnce(codec.WithRetryAfter(convertError(0, ev.Response.Error), nil))
			}
			return d.emitErrorOnce(ir.NewError(ir.ErrUpstream, 0, "",
				"upstream response "+ev.Response.Status))
		}
		return d.emitErrorOnce(streamError(ev, "upstream response failed"))
	}
	d.done = true
	d.sawBusinessStop = true
	d.terminal.SawTerminalSignal = true
	out := d.start(ev)
	// 部分网关漏发或干脆不发中间 item 帧，工具调用与正文只出现在终态
	// response.output 快照里：对未收到过 output_item.done 的条目按 done 回补，
	// 复用 backfill/closed 去重与分叉忽略语义（对齐 new-api finish 遍历 output）。
	if ev.Response != nil {
		for i := range ev.Response.Output {
			if d.itemDoneSeen[i] {
				continue
			}
			out = append(out, d.itemDone(wireStreamEvent{
				Type: evOutputItemDone, OutputIndex: i, Item: &ev.Response.Output[i],
			})...)
		}
	}
	out = append(out, d.resolveUnnamedTools(ev)...)
	out = append(out, d.closeAll()...)

	// 响应侧回执（completed_at / 缓存诊断 / 审核结果）只在终止帧的 response
	// 对象里，收到后挂在 EvMessageDelta 上交给聚合器。
	var completedAt int64
	var cacheDiag, moderation json.RawMessage
	var metadata map[string]string
	if ev.Response != nil {
		if ev.Response.Usage != nil {
			u := convertUsage(*ev.Response.Usage)
			d.usage = &u
			if cacheWriteTTLDetailsGiven(*ev.Response.Usage) {
				d.droppedCacheWriteTTL++
			}
		}
		d.stopReason = stopReasonFor(ev.Response)
		if n := incompleteReasonDecodeNote(ev.Response); n != "" {
			d.notes = append(d.notes, n)
		}
		if ev.Response.ServiceTier != "" {
			d.serviceTier = ev.Response.ServiceTier
		}
		// 响应侧回执随终止帧的 response 对象抵达。显式 null 等同没给
		//（同非流式 DecodeResponseLossy 判据），不把 4 字节字面量当成回执。
		completedAt = ev.Response.CompletedAt
		if len(ev.Response.PromptCacheDiagnostics) > 0 && string(ev.Response.PromptCacheDiagnostics) != "null" {
			cacheDiag = ev.Response.PromptCacheDiagnostics
		}
		if len(ev.Response.Moderation) > 0 && string(ev.Response.Moderation) != "null" {
			moderation = ev.Response.Moderation
		}
		// response.metadata 回显客户端关联键值，同族往返要带回。
		if len(ev.Response.Metadata) > 0 {
			metadata = ev.Response.Metadata
		}
		// 非默认请求旋钮回显：与 start() 同判据，bool 跨帧去重只计一次。
		if responseParamEchoPayload(ev.Response) {
			d.paramEchoDropped = true
		}
		// 输入推理项处置回执：与 start() 同判据，跨帧去重只记首次非空数组的条数。
		if n := inputTransformationsPayload(ev.Response.InputTransformations); n > 0 && d.inputTransformationsDropped == 0 {
			d.inputTransformationsDropped = n
		}
		// 托管工具用量回执：与 start() 同判据，跨帧去重只记首次真载荷。
		if toolUsagePayload(ev.Response.ToolUsage) && d.toolUsageDropped == 0 {
			d.toolUsageDropped = 1
		}
	}
	// 事件名 response.incomplete 本身已声明回合未完成：部分兼容网关内嵌 response 漏写
	// status/incomplete_details（或误带 status:"completed"），只看内嵌字段会跌回 end_turn
	// 甚至 tool_use，连 Responses 同族客户端都收到伪造的 response.completed（LiteLLM 同样
	// 直接按 event_type=="response.incomplete" 判 length）。对齐非流与 status:"incomplete"
	// 无 reason 的既定口径（StopMaxTokens）；保留流中拒答优先级，已明确的 content_filter/
	// StopMaxMessages/StopSteered/StopIncomplete 等不动。
	if ev.Type == evIncomplete {
		// 与 stopReasonFor 同口径：拒答优先于「无显式 reason 的 incomplete」兜底。
		// 流里见过拒答（d.refused）但收尾快照 output 为空（条目已逐帧下发）时，
		// stopReasonFor 会跌回 max_tokens；只要 incomplete_details 没给显式 reason，
		// 就改判 content_filter。显式 reason（如 max_output_tokens）仍是上游更明确
		// 的表态，不动。
		bareIncomplete := ev.Response == nil || ev.Response.IncompleteDetails == nil ||
			ev.Response.IncompleteDetails.Reason == ""
		if d.refused && (d.stopReason == "" || d.stopReason == ir.StopEndTurn ||
			(bareIncomplete && d.stopReason == ir.StopMaxTokens)) {
			d.stopReason = ir.StopContentFilter
		} else if d.stopReason == "" || d.stopReason == ir.StopEndTurn || d.stopReason == ir.StopToolUse {
			d.stopReason = ir.StopMaxTokens
		}
	}
	// 流里见过拒答就改判，除非收尾帧已经给出一个非正常结束的原因——
	// 那是上游更明确的表态（比如同时被截断）。
	if d.refused && (d.stopReason == "" || d.stopReason == ir.StopEndTurn) {
		d.stopReason = ir.StopContentFilter
	}
	// 拒答优先于工具调用（与 stopReasonFor 同口径），故工具兜底放在拒答之后，
	// 且只覆盖空/end_turn：max_tokens、content_filter、incomplete 等更明确原因不动。
	if d.sawToolCall && (d.stopReason == "" || d.stopReason == ir.StopEndTurn) {
		d.stopReason = ir.StopToolUse
	}
	delta := ir.Event{Type: ir.EvMessageDelta, StopReason: d.stopReason, Usage: d.usage,
		ServiceTier: d.serviceTier, CompletedAt: completedAt,
		PromptCacheDiagnostics: cacheDiag, Moderation: moderation, Metadata: metadata}
	if delta.StopReason == "" {
		delta.StopReason = ir.StopEndTurn
	}
	d.terminal.StopReason = delta.StopReason
	d.terminal.State = ir.TerminalStateForStopReason(delta.StopReason)
	d.terminal.Usage = d.usage
	return append(out, delta, ir.Event{Type: ir.EvMessageStop})
}

func (d *streamDecoder) closeAll() []ir.Event {
	d.dropUnnamedTools()
	d.dropPending()
	out := make([]ir.Event, 0, len(d.open))
	for _, s := range d.open {
		out = append(out, ir.Event{Type: ir.EvBlockStop, Index: s.index})
		d.closed[s.key] = struct{}{}
	}
	d.open = nil
	return out
}

// backfill 用 part 级 done 帧携带的完整终态补齐尚未发出的后缀，块尚未开时补开。
// done 帧带的是完整值而不是新一份内容：只发终态不发增量的 done-only 上游，
// 整段正文只在这类帧里出现，整帧丢掉就一个字都到不了客户端。
// 块已关就不动：再发增量会被追加到已定稿的条目上（对齐 new-api
// mergeFinalValue 的 block.Stopped 判据）。
func (d *streamDecoder) backfill(key string, kind ir.BlockType, full string, typ ir.EventType) []ir.Event {
	if full == "" {
		return nil
	}
	if _, closed := d.closed[key]; closed {
		return nil
	}
	idx, opened := d.slot(key, kind)
	suffix, ok := missingSuffix(d.delivered(idx), full)
	if !ok {
		return opened
	}
	d.accText(idx, suffix)
	return append(opened, ir.Event{Type: typ, Index: idx, Text: suffix})
}

// completeItemParts 从 output_item.done 的 message content 回补正文：
// done-only 上游的整条正文只在这里出现。part 在数组里的位置就是它的
// content_index，与流式 part 帧的寻址一致。
func (d *streamDecoder) completeItemParts(oi int, raw json.RawMessage) []ir.Event {
	if len(raw) == 0 {
		return nil
	}
	var parts []wirePart
	if err := json.Unmarshal(raw, &parts); err != nil {
		return nil
	}
	var out []ir.Event
	for n := range parts {
		switch parts[n].Type {
		case partOutputText, partRefusal, "":
			// 逐 token 概率没有 IR 槽位：只探测计数、经 Notes() 报出。空数组 [] 是
			// 未请求 top_logprobs 时的规范值，不算载荷（见 hasLogProbsPayload）。
			if hasLogProbsPayload(parts[n].LogProbs) {
				d.droppedLogprobs++
			}
			kind := ir.BlockText
			if parts[n].Type == partRefusal {
				d.refused = true
				kind = ir.BlockRefusal
			}
			out = append(out, d.backfill(partKey(oi, n), kind,
				partText(&parts[n]), ir.EvTextDelta)...)
			out = append(out, d.doneCitations(partKey(oi, n), &parts[n])...)
		default:
			// done-only 上游把整条正文只放在 output_item.done 里；其中未映射的
			// part 种类（如音频输出、日后新增的 part 型）此前被这个 switch 静默
			// 跳过——连「丢了个 part」都不说。与流式 part 帧路径
			// （content_part.added 的 default，见上面 droppedMsgParts++）同口径
			// 计数，经 Notes() 报出：同一类丢弃不能一条路径报、另一条不报。空
			// type 已在上面 case 里按「缺字段的文本」处理，落到这里的一定是未知
			// 的非空种类，故无需再判空。
			d.droppedMsgParts++
		}
	}
	return out
}

// doneCitations 从 done 帧的 part 快照回补来源标注：漏发 annotation.added
// 增量帧的网关，标注只在终态里出现。只挂到已存在的正文槽位（backfill
// 可能刚补开）；没有槽位说明该 part 没有正文，标注无处依附。
// 官方 Responses 流会在 annotation.added、content_part.done、output_item.done
// 三处携带同一批标注，而实时桥接 StreamDecoder 直接对接目标 StreamEncoder、
// 不经过聚合器，故必须按槽位滤掉已发引用，否则客户端每条引用累加三份。
func (d *streamDecoder) doneCitations(key string, p *wirePart) []ir.Event {
	if p == nil {
		return nil
	}
	cs, dropped := decodeAnnotations(p.Annotations)
	// 终态快照里的非 url_citation 标注同样计数：漏发 annotation.added 增量帧
	// 的网关，标注只在这里出现，两条路径口径必须一致。
	d.droppedNonURLCites += dropped
	if len(cs) == 0 {
		return nil
	}
	idx, ok := d.lookup(key)
	if !ok {
		return nil
	}
	cs = d.freshCitations(key, cs)
	if len(cs) == 0 {
		return nil
	}
	return []ir.Event{{Type: ir.EvCitation, Index: idx, Citations: cs}}
}

// freshCitations 过滤掉该槽位此前已发出的引用（含本批内部重复），只保留新引用
// 并记入已发集合；判等与 ir.DedupeCitations 保持一致。
func (d *streamDecoder) freshCitations(key string, cs []ir.Citation) []ir.Citation {
	if len(cs) == 0 {
		return nil
	}
	seen := d.seenCites[key]
	if seen == nil {
		seen = map[citeSeenKey]struct{}{}
		if d.seenCites == nil {
			d.seenCites = map[string]map[citeSeenKey]struct{}{}
		}
		d.seenCites[key] = seen
	}
	var out []ir.Citation
	for _, c := range cs {
		k := citeSeenKey{raw: string(c.Raw), url: c.URL, start: c.Start, end: c.End}
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, c)
	}
	return out
}

// missingSuffix 判 done 帧携带的完整终态与已发出前缀的关系：终态是已发内容的
// 延长才补缺失后缀；一致（增量已给全）或分叉（上游自相矛盾）都不补——分叉时
// 保留已下发的增量，不追加成畸形正文。new-api mergeFinalValue 与 cc-switch
// missing_suffix 用的是同一套判据。
func (d *streamDecoder) recordSummaryPartText(key string, summaryIndex int, delta string) {
	if delta == "" {
		return
	}
	if d.summaryDelivered == nil {
		d.summaryDelivered = map[string]map[int]string{}
	}
	m := d.summaryDelivered[key]
	if m == nil {
		m = map[int]string{}
		d.summaryDelivered[key] = m
	}
	m[summaryIndex] += delta
}

// backfillSummaryPart 按 summary_index 的本段已发前缀回补 done 帧缺失后缀，
// 发出的后缀同时计入整块槽位正文，item.done 的汇总快照回补据此不会重复。
func (d *streamDecoder) backfillSummaryPart(key string, summaryIndex int, full string) []ir.Event {
	if full == "" {
		return nil
	}
	if _, closed := d.closed[key]; closed {
		return nil
	}
	deliveredPart := ""
	if m := d.summaryDelivered[key]; m != nil {
		deliveredPart = m[summaryIndex]
	}
	suffix, ok := missingSuffix(deliveredPart, full)
	if !ok {
		return nil
	}
	idx, opened := d.slot(key, ir.BlockThinking)
	d.accText(idx, suffix)
	d.recordSummaryPartText(key, summaryIndex, suffix)
	return append(opened, ir.Event{Type: ir.EvThinkingDelta, Index: idx, Text: suffix})
}

func missingSuffix(delivered, full string) (string, bool) {
	if !strings.HasPrefix(full, delivered) || full == delivered {
		return "", false
	}
	return full[len(delivered):], true
}

// accText 把刚发出的增量记进槽位账，供 done 帧回补时判前缀。
func (d *streamDecoder) accText(index int, delta string) {
	for i := range d.open {
		if d.open[i].index == index {
			d.open[i].text += delta
			return
		}
	}
}

// delivered 读出该块已发出的内容前缀。
func (d *streamDecoder) delivered(index int) string {
	for _, s := range d.open {
		if s.index == index {
			return s.text
		}
	}
	return ""
}

// Finish 处理上游没发终止帧就断流的情况：判 PrematureEOF 只发一次 EvError。
func (d *streamDecoder) Finish() []ir.Event {
	if d.done || d.irHalted {
		return nil
	}
	d.done = true
	d.terminal.State = ir.TerminalPrematureEOF
	d.dropUnnamedTools()
	d.dropPending()
	return d.emitErrorOnce(codec.PrematureEOFError())
}

// absorbFailed 在已对外发出裸 error 后吸收后续 response.failed 的内部详情，
// 只更新 TerminalInfo 与内部 usage/errCause，绝不向 IR 返回值追加事件。
func (d *streamDecoder) absorbFailed(ev wireStreamEvent) {
	d.sawBusinessStop = true
	d.terminal.SawTerminalSignal = true
	if ev.Response != nil && ev.Response.Usage != nil {
		u := convertUsage(*ev.Response.Usage)
		d.usage = &u
		d.terminal.Usage = d.usage
		if cacheWriteTTLDetailsGiven(*ev.Response.Usage) {
			d.droppedCacheWriteTTL++
		}
	}
	if fe := streamError(ev, ""); fe != nil && fe.Message != "" {
		// 合并后的详情写进 ErrorCode 旁注由 TerminalInfo 反映，首条已发出的
		// 客户端错误帧字节不撤回；原始 code 保留用于服务端排障。
		if fe.Code != "" {
			d.terminal.ErrorCode = fe.Code
		}
	}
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
		if e.Code != "" {
			d.terminal.ErrorCode = e.Code
		}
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

// lateClosedPart 判定增量/part 帧是否落在已闭合的槽位上（同一 item 或身份缺省）。
// 若上游复用同一 output_index 但携带了不同的非空 item_id，视为新条目放行。
func (d *streamDecoder) lateClosedPart(key string, oi int, itemID string) bool {
	if _, closed := d.closed[key]; !closed {
		return false
	}
	closedID := d.closedItemID[oi]
	return itemID == "" || closedID == "" || itemID == closedID
}

// slot 取键对应的块索引，首次出现时同时产出 block_start。
func (d *streamDecoder) slot(key string, kind ir.BlockType) (int, []ir.Event) {
	if idx, ok := d.lookup(key); ok {
		return idx, nil
	}
	idx := d.allocate(key)
	block := ir.Block{Type: kind}
	switch kind {
	case ir.BlockThinking:
		block.Thinking = &ir.Thinking{SignatureFrom: Name}
	case ir.BlockToolUse:
		block.ToolUse = &ir.ToolUse{}
	}
	return idx, []ir.Event{{Type: ir.EvBlockStart, Index: idx, Block: &block}}
}

func (d *streamDecoder) lookup(key string) (int, bool) {
	for _, s := range d.open {
		if s.key == key {
			return s.index, true
		}
	}
	return 0, false
}

func (d *streamDecoder) allocate(key string) int {
	idx := d.next
	d.next++
	d.open = append(d.open, slot{key: key, index: idx})
	return idx
}

// forget 移除该条目下的槽位，让 closeAll 不再重复闭合它们。
// 键同时记入 closed：迟到的 part 级 done 帧不得再往这些块上回补。
func (d *streamDecoder) forget(prefix string) {
	for k := range d.toolArgBase {
		if strings.HasPrefix(k, prefix) {
			delete(d.toolArgBase, k)
		}
	}
	for k := range d.toolArgReplay {
		if strings.HasPrefix(k, prefix) {
			delete(d.toolArgReplay, k)
		}
	}
	kept := d.open[:0]
	for _, s := range d.open {
		if strings.HasPrefix(s.key, prefix) {
			d.closed[s.key] = struct{}{}
			continue
		}
		kept = append(kept, s)
	}
	d.open = kept
}

// 槽位键都以 output_index 开头，itemDone 靠这个前缀找到该条目的全部块。
func partKey(output, content int) string { return fmt.Sprintf("%d:part:%d", output, content) }
func callKey(output int) string          { return fmt.Sprintf("%d:call", output) }
func reasoningKey(output int) string     { return fmt.Sprintf("%d:reasoning", output) }

func partText(p *wirePart) string {
	if p.Text != "" {
		return p.Text
	}
	return p.Refusal
}

// DecodeResponse 解非流式响应。数据面对上游一律流式，
// 这条路径只在探测之类的接口用到。
func DecodeResponse(body []byte) (*ir.Response, error) {
	resp, _, err := DecodeResponseLossy(body)
	return resp, err
}

// normalizeResponseFloatTimestamps 把顶层 created_at / completed_at 的浮点秒字面量
// （如官方 openai Python SDK model_dump_json() 产出的 "created_at":1700000000.0）归一成
// 整秒 JSON 数字。官方 SDK 将两字段声明为 float，经 FastAPI/LiteLLM 等 Python 中转回传时
// 整数秒也会带 ".0"，而 wireResponse 与 IR 的时间槽位是 int64 Unix 秒，不能因此拒解整条响应。
// 非浮点字面量（整数、null、非数字或非法 JSON）原样返回，保持原有严格校验与报错不变。
func normalizeResponseFloatTimestamps(body []byte) []byte {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil || obj == nil {
		return body
	}
	changed := false
	for _, key := range []string{"created_at", "completed_at"} {
		raw, ok := obj[key]
		if !ok {
			continue
		}
		s := strings.TrimSpace(string(raw))
		if !strings.ContainsAny(s, ".eE") || strings.HasPrefix(s, `"`) {
			continue
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || math.Abs(f) >= 1e15 {
			continue
		}
		obj[key] = json.RawMessage(strconv.FormatInt(int64(math.Round(f)), 10))
		changed = true
	}
	if !changed {
		return body
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return body
	}
	return out
}

// DecodeResponseLossy 实现 codec.LossyResponseDecoder：除响应外交出解码
// 损耗说明（当前只有一类——没有映射的托管输出项）。
func DecodeResponseLossy(body []byte) (*ir.Response, []string, error) {
	var w wireResponse
	if err := json.Unmarshal(normalizeResponseFloatTimestamps(body), &w); err != nil {
		return nil, nil, ir.NewError(ir.ErrUpstream, 0, "",
			fmt.Sprintf("undecodable response: %v", err))
	}
	// 终态失败的响应不得伪造成 completed：failed/cancelled 的 output 往往
	// 是空的，错误只在 error 字段上，照解会产出一份 200 空「成功」，
	// 与流式路径遇到 failed 帧的口径相反。错误归类与 decodeErrorBody 同源。
	switch w.Status {
	case "failed", "cancelled":
		if w.Error == nil {
			return nil, nil, ir.NewError(ir.ErrUpstream, 0, "",
				"upstream response "+w.Status)
		}
		return nil, nil, codec.WithRetryAfter(convertError(0, w.Error), nil)
	}
	// completed/incomplete 外壳包非空 error 体（与流式 complete 的
	// wireErrorPresent 判据一致）：上游已报错，不得洗成半截正常正文。
	if wireErrorPresent(w.Error) {
		return nil, nil, codec.WithRetryAfter(convertError(0, w.Error), nil)
	}
	// queued/in_progress 等非终态：上游还没生成完。解下去会得到一份
	// 内容残缺的「正常」响应，按可重试的上游错误处理，让调用方换目标
	// 或稍后重试。
	switch w.Status {
	case "", "completed", "incomplete":
	default:
		return nil, nil, ir.NewError(ir.ErrUpstream, 0, "",
			"upstream returned non-terminal status "+w.Status)
	}
	out := &ir.Response{
		ID:          w.ID,
		Model:       w.Model,
		StopReason:  stopReasonFor(&w),
		Content:     []ir.Block{},
		ServiceTier: w.ServiceTier,
		Created:     w.CreatedAt,
		CompletedAt: w.CompletedAt,
	}
	// 显式 null 等同没给（同 Metadata 判据）：不把 4 字节字面量当成有回执。
	if len(w.PromptCacheDiagnostics) > 0 && string(w.PromptCacheDiagnostics) != "null" {
		out.ResponsesPromptCacheDiagnostics = w.PromptCacheDiagnostics
	}
	if len(w.Moderation) > 0 && string(w.Moderation) != "null" {
		out.ResponsesModeration = w.Moderation
	}
	// response.metadata 是客户端关联键值的回显（与请求侧同源），同族往返要
	// 原值带回；空 map 等同没给，不占位。
	if len(w.Metadata) > 0 {
		out.ClientMetadata = w.Metadata
	}
	if w.Usage != nil {
		out.Usage = convertUsage(*w.Usage)
	}
	hosted := 0
	logprobs := 0
	nonURLCites := 0
	phases := 0
	itemStatuses := 0
	mergedSummary := 0
	callIDRewrites := 0
	for _, item := range w.Output {
		// 条目级 status 未完成标记（in_progress/incomplete）没有 IR 槽位，且同族
		// 编码器把每个条目一律改写成 completed：探测计数、经注记报出，判据与流式
		// itemDone 相同。对所有条目类型生效，故放在 switch 之前；completed 常态不计。
		if item.Status != "" && item.Status != "completed" {
			itemStatuses++
		}
		switch item.Type {
		case itemMessage:
			// 逐 token 概率没有 IR 槽位：只探测计数、经注记报出，
			// 判据与流式 completeItemParts 相同。
			logprobs += countLogprobsParts(item.Content)
			// phase 同流式：IR 响应模型无消息级槽位，探测计数经注记报出。
			if item.Phase != "" {
				phases++
			}
			blocks, droppedNonURL, err := decodeContent(item.Content)
			if err != nil {
				return nil, nil, ir.NewError(ir.ErrUpstream, 0, "",
					fmt.Sprintf("undecodable output content: %v", err))
			}
			if item.ID != "" {
				for bi := range blocks {
					blocks[bi].MessageItemID = item.ID
				}
			}
			nonURLCites += droppedNonURL
			out.Content = append(out.Content, blocks...)
		case itemFunctionCall:
			tid := resolveToolCallID(item.CallID, item.ID)
			if tid != item.CallID {
				callIDRewrites++
			}
			out.Content = append(out.Content, ir.Block{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{
				ID:                 tid,
				Name:               item.Name,
				Input:              item.Arguments,
				ItemID:             item.ID,
				ResponsesCaller:    item.Caller,
				ResponsesNamespace: item.Namespace,
				ResponsesAsync:     item.Async,
			}})
		case itemCustomToolCall:
			// 自由文本入参原文进 InputText，Input 放 {"input":…} 投影，
			// 口径与请求侧 appendItem 相同。
			tid := resolveToolCallID(item.CallID, item.ID)
			if tid != item.CallID {
				callIDRewrites++
			}
			out.Content = append(out.Content, ir.Block{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{
				ID:                 tid,
				Name:               item.Name,
				Kind:               ir.ToolCustom,
				InputText:          item.Input,
				Input:              string(ir.MarshalCustomInput(item.Input)),
				ItemID:             item.ID,
				ResponsesCaller:    item.Caller,
				ResponsesNamespace: item.Namespace,
				ResponsesAsync:     item.Async,
			}})
		case itemReasoning:
			text := joinSummary(item.Summary)
			if len(item.Summary) > 1 {
				mergedSummary += len(item.Summary) - 1
			}
			if text != "" {
				if rawText := decodeReasoningContent(item.Content); rawText != "" {
					out.Content = append(out.Content,
						ir.Block{Type: ir.BlockThinking, Thinking: &ir.Thinking{
							Text: text, Signature: item.EncryptedContent,
							SignatureFrom: Name, ItemID: item.ID,
						}},
						ir.Block{Type: ir.BlockThinking, Thinking: &ir.Thinking{
							Text: rawText, ContentChannel: true,
						}},
					)
					continue
				}
			}
			// 多段摘要（官方 summary 数组按序给出多个 part）被 joinSummary 首尾
			// 相接成一条：文本保全，但 part 边界与 summary_index 寻址丢失。这与
			// 流式对 summary_index>0 帧计数（d.mergedSummary）是同一次折叠，按
			// 规则 b 出同一条注记。聚合响应里 wireSummary 不带 index，「额外段数」
			// 即 len-1；单段（len<=1）无折叠、不计数。
			contentChannel := false
			if text == "" {
				// summary 为空时正文在 content 数组（reasoning_text）：
				// 双路径兜底，不读整条思考正文静默丢掉。走 content 通道的
				// 要标记 ContentChannel——同族回写时发 reasoning_text 而非
				// summary_text，否则一次往返就把加密推理正文挪进了摘要通道。
				text = decodeReasoningContent(item.Content)
				contentChannel = text != ""
			}
			out.Content = append(out.Content, ir.Block{Type: ir.BlockThinking, Thinking: &ir.Thinking{
				Text:           text,
				Signature:      item.EncryptedContent,
				SignatureFrom:  Name,
				ItemID:         item.ID,
				ContentChannel: contentChannel,
			}})
		default:
			// 托管输出项与未来的新条目类型：没有映射，整项丢弃并计数，
			// 口径与流式 itemDone 的 default 相同。
			if item.Type != "" {
				hosted++
			}
		}
	}
	var notes []string
	if n := incompleteReasonDecodeNote(&w); n != "" {
		notes = append(notes, n)
	}
	if w.Usage != nil && cacheWriteTTLDetailsGiven(*w.Usage) {
		notes = append(notes, cacheWriteTTLDetailsDropNote(1))
	}
	if hosted > 0 {
		notes = append(notes, codec.HostedOutputItemsNote(hosted))
	}
	if logprobs > 0 {
		notes = append(notes, codec.LogProbsDropNote(logprobs))
	}
	if nonURLCites > 0 {
		notes = append(notes, codec.NonURLCitationDropNote(nonURLCites))
	}
	if phases > 0 {
		notes = append(notes, codec.ResponsePhaseDropNote(phases))
	}
	if itemStatuses > 0 {
		notes = append(notes, codec.ResponseItemStatusDropNote(itemStatuses))
	}
	if mergedSummary > 0 {
		notes = append(notes, codec.ResponseMergedSummaryNote(mergedSummary))
	}
	// 非默认请求旋钮回显（tool_choice / parallel_tool_calls / text / truncation）：
	// IR 无槽位，出站必填补齐写默认或整体缺席，探测非默认载荷后经注记报出，
	// 判据与流式 start()/complete() 相同（规则 b）。
	if responseParamEchoPayload(&w) {
		notes = append(notes, codec.ResponseParamEchoDropNote(1))
	}
	// 输入推理项处置回执（input_transformations）：IR 无槽位，探测真载荷（非空
	// 数组）计数报出，判据与流式 start()/complete() 相同（规则 b）。空壳不计（规则 a）。
	if n := inputTransformationsPayload(w.InputTransformations); n > 0 {
		notes = append(notes, codec.InputTransformationsDropNote(n))
	}
	// 托管工具用量回执（tool_usage）：IR 无槽位，探测真载荷（含 image_gen/web_search
	// 子对象的对象）报出，判据与流式 start()/complete() 相同（规则 b）。空壳不计（规则 a）。
	if toolUsagePayload(w.ToolUsage) {
		notes = append(notes, codec.ToolUsageDropNote(1))
	}
	// 上游同时省略 call_id 与条目 id 时 ToolUse.ID 为空：合成配对用 ID（仅 IR 槽，
	// 不发明 ItemID），否则跨族编码 Anthropic/Chat 出站工具 id 为空串被 SDK 拒收。
	synthSeq := 0
	for i := range out.Content {
		b := &out.Content[i]
		if b.Type == ir.BlockToolUse && b.ToolUse != nil && b.ToolUse.ID == "" {
			synthSeq++
			b.ToolUse.ID = codec.SynthToolID(out.ID, b.ToolUse.Name, synthSeq)
		}
	}
	if callIDRewrites > 0 {
		notes = append(notes, noteToolCallIDFallback)
	}
	return out, notes, nil
}

// inputTransformationsPayload 判定 response.input_transformations 是否带了真载荷：
// 返回被扣留的输入推理项条数。null/缺省/空数组一律 0（空壳，规则 a）。官方该键
// 恒为数组（每条 {id, action:"removed", reason, type:"reasoning"}）；解不出数组的
// 异形/损坏值按「存在」保守计 1（同 hasLogProbsPayload 口径，真实丢弃宁可报不可漏），
// 用 RawMessage 收 Probe 槽，畸形值不新增拒绝路径。流式与非流式共用本判据（规则 b）。
func inputTransformationsPayload(raw json.RawMessage) int {
	if len(raw) == 0 {
		return 0
	}
	if s := strings.TrimSpace(string(raw)); s == "" || s == "null" {
		return 0
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return 1
	}
	return len(items)
}

// toolUsagePayload 判定 response.tool_usage 是否带了真载荷：官方 ToolUsage 是对象
// {image_gen:{...}, web_search:{num_requests}}（两键均 required），单独汇总托管工具
// 用量。null/缺省/空对象 {} 一律 false（空壳，规则 a）；含非 null 的 image_gen 或
// web_search 子对象才算真载荷（即便计数为 0，上游选择上报托管用量即承载信息）。
// 解不出对象的异形/损坏值按「存在」保守计 true（同 hasLogProbsPayload 口径，真实丢弃
// 宁可报不可漏），用 RawMessage 收 Probe 槽，畸形值不新增拒绝路径。流式与非流式共用
// 本判据（规则 b）。
func toolUsagePayload(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	if s := strings.TrimSpace(string(raw)); s == "" || s == "null" {
		return false
	}
	var obj struct {
		ImageGen  json.RawMessage `json:"image_gen"`
		WebSearch json.RawMessage `json:"web_search"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return true
	}
	nonNull := func(r json.RawMessage) bool {
		return len(r) > 0 && strings.TrimSpace(string(r)) != "null"
	}
	return nonNull(obj.ImageGen) || nonNull(obj.WebSearch)
}

// responseParamEchoPayload 判定 response 对象是否携带了**非默认**的请求旋钮回显
// （官方 response.tool_choice / parallel_tool_calls / text / truncation）。这四个键
// 是官方响应对象的必填/常见键，默认回显（tool_choice:"auto"、parallel_tool_calls:true、
// text:{format:{type:"text"},verbosity:"medium"}、truncation:"disabled"）是每份响应
// 都带的 ubiquitous 结构回声：出站必填补齐照实写默认（tool_choice/parallel_tool_calls）
// 或 SDK 按相同默认兜底缺席键（text/truncation），无丢失，计入会对每份正常响应误报
// （与 ir.Response SystemFingerprint/Created「ubiquitous 结构回声不报」同档，也与
// ResponseItemStatusDropNote 不计 "completed" 同规——假阳性与漏报同样是缺口）。
// 只有偏离默认才承载客户端本轮的明确意图、被出站改写成默认或省略时构成真实丢失：
//   - tool_choice：非 null 且不是 "auto" 字符串（"none"/"required"/指名函数等对象
//     形态都算；异形按存在保守计数，同 hasLogProbsPayload 口径）；
//   - parallel_tool_calls：显式 false（true 是默认；出站必填补齐写 true，
//     false→true 是语义反转）；
//   - text：format.type 非空且非 "text"（json_schema/json_object 等），或 verbosity
//     非空且非 "medium"（low/high）；空壳 {} 与纯默认组合不计；
//   - truncation："auto"（"disabled" 是默认）。
//
// 显式 null 等同没给（同 moderation/metadata 回执判据）。流式与非流式共用本判据
// （规则 b）。
func responseParamEchoPayload(r *wireResponse) bool {
	if r == nil {
		return false
	}
	if len(r.ToolChoice) > 0 {
		if s := strings.TrimSpace(string(r.ToolChoice)); s != "" && s != "null" && s != `"auto"` {
			return true
		}
	}
	if r.ParallelToolCalls != nil && !*r.ParallelToolCalls {
		return true
	}
	if r.Truncation == "auto" {
		return true
	}
	if t := r.Text; t != nil {
		if t.Format != nil && t.Format.Type != "" && t.Format.Type != "text" {
			return true
		}
		if t.Verbosity != "" && t.Verbosity != "medium" {
			return true
		}
	}
	return false
}

// hasLogProbsPayload 判定一个 part 的 logprobs 字段是否真的带了逐 token 概率载荷。
// responses 官方把 output_text.logprobs 建模为必填、非空的 LogProb 数组，未请求
// top_logprobs 时其规范值是空数组 []——空数组意味着「上游根本没给概率」，不能计入
// 丢弃，否则每条普通 output_text 响应都会误报 LogProbsDropNote，违反「注记当且仅当
// 真实丢弃」这条不变量（误报与漏报同样是缺口）。只有解析出至少一个数组元素才算真
// 载荷；无法解析成数组时（异形/损坏）按「存在」保守计数，交由内容解码路径负责报错，
// 真实丢弃宁可报、不可漏。字符串比较只用来剔掉 null 字面量，不用来判空数组——避免
// 对 `[ ]` 这类带空白的合法空数组漏判。
func hasLogProbsPayload(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	if s := strings.TrimSpace(string(raw)); s == "" || s == "null" {
		return false
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return true
	}
	return len(entries) > 0
}

// countLogprobsParts 数 content 数组里带 logprobs 载荷的 part 数（逐 token
// 概率没有 IR 槽位，只探测计数）。解析失败按零计：内容解码由调用方负责，
// 这里不因同一份原文报两次错。
func countLogprobsParts(raw json.RawMessage) int {
	if len(raw) == 0 {
		return 0
	}
	var parts []wirePart
	if err := json.Unmarshal(raw, &parts); err != nil {
		return 0
	}
	n := 0
	for _, p := range parts {
		if hasLogProbsPayload(p.LogProbs) {
			n++
		}
	}
	return n
}

func DecodeError(status int, header http.Header, body []byte) *ir.Error {
	return codec.WithRetryAfter(decodeErrorBody(status, body), header)
}

func decodeErrorBody(status int, body []byte) *ir.Error {
	// 字段类型不匹配不算「什么都没解到」：外层 body 已是合法 JSON，Go 的
	// 解码器记下类型错误后仍会解完其余键——message 写成数字时，解得好的
	// code/type 不能跟着一起丢，归因靠的是它们。
	var env wireErrorEnvelope
	_ = json.Unmarshal(body, &env)
	// 守卫看 message/type/code 任一非空：只给 code 不给 message 的错误体同样是错误，
	// 漏检会把失败当成空成功返回给客户端。
	if wireErrorPresent(&env.Error) {
		return codec.WithParam(convertError(status, &env.Error), body)
	}
	// 有些错误是裸的 response 对象，错误挂在 error 字段上。
	var resp wireResponse
	_ = json.Unmarshal(body, &resp)
	if wireErrorPresent(resp.Error) {
		return codec.WithParam(convertError(status, resp.Error), body)
	}
	// 两种规范形状都没解出 message/type/code：救 code，消息回落原文。
	code := string(env.Error.Code)
	if code == "" {
		code = env.Error.Type
	}
	if code == "" && resp.Error != nil {
		code = string(resp.Error.Code)
		if code == "" {
			code = resp.Error.Type
		}
	}
	if code != "" {
		return codec.WithParam(codec.SalvagedError(status, body, code), body)
	}
	// 两种规范形状都不匹配：尽力从任意形状里挖消息，挖不到才回落状态码描述。
	return codec.WithParam(codec.FallbackError(status, body), body)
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
	// err.Code 存原 code（缺 code 时才落 type）；分类则 code 与 type 双查、code 优先。
	rawCode := strings.TrimSpace(string(e.Code))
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

func wireErrorPresent(e *wireError) bool {
	return e != nil && (e.Message != "" || e.Type != "" || string(e.Code) != "")
}

// mergeWireError 把 src 中的非空字段覆盖到 dst 上（逐字段合并而非整层二选一）。
func mergeWireError(dst *wireError, src *wireError) {
	if src == nil {
		return
	}
	if src.Type != "" {
		dst.Type = src.Type
	}
	if string(src.Code) != "" {
		dst.Code = src.Code
	}
	if src.Message != "" {
		dst.Message = src.Message
	}
	if src.Param != "" {
		dst.Param = src.Param
	}
}

// streamError 提取错误帧的错误体：三层逐字段非空合并（底层为帧顶层平铺的
// code/message/param，中层 response.error 覆盖，顶层 error 对象最高优先级覆盖），
// 避免只取一层丢掉其余层已给出的 type/code/message。三层都无消息时用 fallbackMsg
// 兜底，不让客户端拿到一个无消息的错误。
func streamError(ev wireStreamEvent, fallbackMsg string) *ir.Error {
	b := wireError{Code: ev.Code, Message: ev.Message, Param: ev.Param}
	if ev.Response != nil {
		mergeWireError(&b, ev.Response.Error)
	}
	mergeWireError(&b, ev.Error)
	if b.Message == "" {
		b.Message = fallbackMsg
	}
	return codec.WithRetryAfter(convertError(0, &b), nil)
}

// cacheWriteTTLDetailsGiven 探测上游是否给了带实际 token 数的缓存写入 TTL
// 档位细分（官方 input_tokens_details.cache_write_tokens_details 的
// ttl_30m_tokens/ttl_12h_tokens）。IR 的 TTL 槽位是 Anthropic 的 5m/1h 档，
// 装不下 OpenAI 的 30m/12h 档（硬映射会伪造计费归因）；总量已经由
// CacheWriteTokens 保留，档位明细只探测计数经注记报出——与 LogProbsDropNote /
// ModalityUsageDropNote 同款「上游给了、IR 无槽位」处置。两档全零视为没给：
// 没有 token 就没有丢失的归因，计了会对常态零值误报。
func cacheWriteTTLDetailsGiven(u wireUsage) bool {
	d := u.InputTokensDetails
	return d != nil && d.CacheWriteTokensDetails != nil &&
		(d.CacheWriteTokensDetails.TTL30mTokens > 0 || d.CacheWriteTokensDetails.TTL12hTokens > 0)
}

// cacheWriteTTLDetailsDropNote 缓存写入 TTL 档位细分丢弃注记（聚合总量不丢）。
// 流式 Notes() 与非流式 DecodeResponseLossy 共用同一措辞。
func cacheWriteTTLDetailsDropNote(n int) string {
	return fmt.Sprintf(
		"dropped %d cache-write TTL breakdown(s) (ttl_30m_tokens/ttl_12h_tokens) from the upstream responses usage: the internal model's cache-write TTL slots are Anthropic's 5m/1h tiers and cannot represent OpenAI's 30m/12h tiers; aggregate cache_write_tokens remains preserved", n)
}

func convertUsage(u wireUsage) ir.Usage {
	// 规范键优先，缺失（零值）时才回退兼容别名与 total-input 差值（The-NeXT-AI
	// normalizeOpenAIResponsesUsage / uni-api 同规则），官方 Responses 恒带规范键不触发。
	input := u.InputTokens
	if input == 0 && u.PromptTokens != 0 {
		input = u.PromptTokens
	}
	output := u.OutputTokens
	if output == 0 && u.CompletionTokens != 0 {
		output = u.CompletionTokens
	}
	if output == 0 && u.TotalTokens > input {
		output = u.TotalTokens - input
	}
	out := ir.Usage{InputTokens: input, OutputTokens: output}
	if u.InputTokensDetails != nil {
		out.CacheReadTokens = u.InputTokensDetails.CachedTokens
		out.CacheWriteTokens = u.InputTokensDetails.CacheWriteTokens
	}
	if out.CacheReadTokens == 0 {
		if u.CacheReadInputTokens != 0 {
			out.CacheReadTokens = u.CacheReadInputTokens
		} else if u.CacheReadTokens != 0 {
			out.CacheReadTokens = u.CacheReadTokens
		}
	}
	if out.CacheWriteTokens == 0 && u.CacheCreationTokens != 0 {
		out.CacheWriteTokens = u.CacheCreationTokens
	}
	// Anthropic 命名顶层别名 cache_creation_input_tokens：与上面已读的
	// cache_read_input_tokens 成对（LiteLLM / Databricks OpenAI 兼容端点透传）。
	if out.CacheWriteTokens == 0 && u.CacheCreationInputTokens != 0 {
		out.CacheWriteTokens = u.CacheCreationInputTokens
	}
	// 本协议的 output_tokens 已含推理，IR 同口径，故只记维度不做扣减。
	if u.OutputTokensDetails != nil {
		out.ReasoningTokens = u.OutputTokensDetails.ReasoningTokens
	}
	// 本协议的 input_tokens 含缓存命中与缓存写入子集，而 IR 的 InputTokens
	// 定义为不含缓存读写的新鲜输入，故一并减去。上游数字不自洽时钳到 0，
	// 不出负数。
	out.InputTokens -= out.CacheReadTokens + out.CacheWriteTokens
	if out.InputTokens < 0 {
		out.InputTokens = 0
	}
	return out
}

func renderUsage(u ir.Usage) wireUsage {
	// 加回缓存命中与缓存写入：本协议的客户端期望 input_tokens 是输入总量。
	input := u.InputTokens + u.CacheReadTokens + u.CacheWriteTokens
	out := wireUsage{
		InputTokens:  input,
		OutputTokens: u.OutputTokens,
		TotalTokens:  input + u.OutputTokens,
	}
	if u.CacheReadTokens > 0 || u.CacheWriteTokens > 0 {
		out.InputTokensDetails = &wireInputDetails{
			CachedTokens:     u.CacheReadTokens,
			CacheWriteTokens: u.CacheWriteTokens,
		}
	}
	// 本协议表达得了推理维度，如实写出，让客户端看得见推理占比。
	if u.ReasoningTokens > 0 {
		out.OutputTokensDetails = &wireOutputDetails{ReasoningTokens: u.ReasoningTokens}
	}
	return out
}

// stopReasonFor 推终止原因。本协议没有单独的 stop_reason 字段：
// 正常结束看 status，截断看 incomplete_details.reason，
// 工具调用则要看 output 里有没有 function_call 条目。
func stopReasonFor(r *wireResponse) ir.StopReason {
	if r == nil {
		return ""
	}
	if r.IncompleteDetails != nil && r.IncompleteDetails.Reason != "" {
		switch r.IncompleteDetails.Reason {
		case "max_output_tokens":
			return ir.StopMaxTokens
		case "max_messages":
			// 消息数上限是独立一档：照 max_tokens 的提示加大输出预算重试
			// 仍会被同一上限拦住，客户端的补救动作是裁剪对话历史。
			return ir.StopMaxMessages
		case "steered":
			// 用户中途转向在安全边界处截断，独立一档：加大输出预算对它毫无
			// 意义（通常已有自动后继），塌进 max_tokens 会让客户端误判补救动作。
			return ir.StopSteered
		case "content_filter":
			// 内容审查拦截必须显式命中，不能依赖 default。
			return ir.StopContentFilter
		default:
			// 未识别的 reason（含 reasoning_deadline_exceeded 等）：上游明说没完成，
			// 但既非安全拦截也非 max_output_tokens 预算——归通用非安全未完成
			// StopIncomplete（Responses 出站仍报 status=incomplete 而不伪造原因），
			// 原值由 incompleteReasonDecodeNote 回带。
			return ir.StopIncomplete
		}
	}
	// 拒答的判定排在工具调用之前：两者同时出现时拒答是更重要的那一维。
	// 判成 tool_use 会让客户端去执行工具，而模型其实是拒绝了。
	//
	// 排在显式 incomplete_details.reason 之后：那是上游对「为什么没完成」的
	// 明确表态，比我方从 part 类型推断出的更可靠。但排在「无 reason 的
	// status:incomplete」兜底之前：输出里明确有拒答 part 时，主导语义是内容
	// 拦截而非预算截断——判成 max_tokens 会指引客户端「抬输出预算重试」（对
	// 拒答徒劳），且与 anthropic 的 refusal→content_filter、本族 completed+拒答
	// →content_filter 分叉（outputHasRefusal 注释明确要求跨族一致）。content_filter
	// 与 max_tokens 同样不驱动工具执行，不破坏未完成响应的工具截断保护。
	if outputHasRefusal(r) {
		return ir.StopContentFilter
	}
	if r.Status == "incomplete" {
		// status 已明言响应未完成（incomplete_details 可空、不带 reason）：
		// 未完成响应里的 function_call 不能驱动客户端执行工具（可能参数截断），
		// 与 LiteLLM response_is_incomplete 无条件覆盖 tool_calls 一致，
		// 也消除终态快照带不带 output 时停因在 max_tokens/tool_use 间漂移。
		return ir.StopMaxTokens
	}
	for _, item := range r.Output {
		// custom_tool_call 同样是一次待执行的调用：漏判会让客户端
		// 以为回答正常结束而不去执行工具。
		if item.Type == itemFunctionCall || item.Type == itemCustomToolCall {
			return ir.StopToolUse
		}
	}
	return ir.StopEndTurn
}

// outputHasRefusal 判断输出里有没有拒答 part。
//
// 上游用一个独立的 part 类型表达拒答，而本协议的 status 仍是 completed，
// 于是「模型拒绝回答」与「模型答完了」在 status 上看不出差别。
// anthropic 入站有原生的 refusal 终止原因（见其 convertStopReason），
// 两边不一致会让同一次拒答在不同入站协议上得到不同的 stop_reason。
func outputHasRefusal(r *wireResponse) bool {
	for _, item := range r.Output {
		if item.Type != itemMessage || len(item.Content) == 0 {
			continue
		}
		var parts []wirePart
		if err := json.Unmarshal(item.Content, &parts); err != nil {
			// content 是字符串形态时解不成 part 数组，那种形态里没有
			// 拒答的表达位置，不是错误。
			continue
		}
		for _, p := range parts {
			if p.Type == partRefusal {
				return true
			}
		}
	}
	return false
}

// renderStatus 是反向映射：出站为客户端合成 response 对象时用。
//
// 本协议没有独立的终止原因字段，工具调用由 output 里的 function_call 条目
// 表达，所以 tool_use 必须回 completed——标成 incomplete 会让客户端
// 以为回答被截断而不去执行工具，整个工具回合就断在这里。
//
// stop_sequence 在本协议里无对应取值，completed 是最接近的表达：
// 命中停止序列确实是一次正常收尾，只是「因何而停」这一位表达不出来。
func renderStatus(s ir.StopReason) (status string, incomplete *wireIncomplete) {
	switch s {
	case ir.StopMaxTokens, ir.StopContextWindow:
		// context_window（输入占满窗口挤断输出）没有本族专属 reason 取值，
		// 归 max_output_tokens：status=incomplete 让客户端不会把半截结果当终稿。
		// 真正的语义无法保留，由 DescribeResponseStopReasonLoss 报折叠注记。
		return "incomplete", &wireIncomplete{Reason: "max_output_tokens"}
	case ir.StopPauseTurn:
		// pause_turn（服务端工具暂停待续跑）不能伪造 max_output_tokens：客户端看到
		// max_output_tokens 会去抬预算，而正确补救是把回合原样续提。这里保留
		// incomplete 状态、reason 留空（官方闭集无对应值），并附折叠注记。
		return "incomplete", nil
	case ir.StopMaxMessages:
		// 本族原值回写：max_messages 与 max_output_tokens 是两回事，
		// 塌档会把「裁剪对话历史」的补救指引换成「加大输出预算」。
		return "incomplete", &wireIncomplete{Reason: "max_messages"}
	case ir.StopSteered:
		// 本族原值回写：steered 是用户转向截断，与 max_output_tokens 的
		// 配额耗尽成因不同，塌档会让客户端误判补救动作。
		return "incomplete", &wireIncomplete{Reason: "steered"}
	case ir.StopContentFilter:
		return "incomplete", &wireIncomplete{Reason: "content_filter"}
	case ir.StopIncomplete:
		// 通用非安全未完成：写 status=incomplete 但省略 reason（闭集 Literal
		// 里也没有能诚实表达的取值，宁可不给原因也不伪造 content_filter /
		// max_output_tokens）。
		return "incomplete", nil
	case ir.StopEndTurn, ir.StopToolUse, ir.StopStopSequence, ir.StopCompaction, "":
		return "completed", nil
	default:
		// 认不出的 IR 取值按普通 incomplete 报（未完成、非安全拦截），不伪造
		// 闭集 content_filter reason。
		return "incomplete", nil
	}
}

// incompleteReasonDecodeNote 为未识别/非预算非安全的 incomplete_details.reason
// 回带原值注记；已知明确档位与 content_filter 不报。
func incompleteReasonDecodeNote(r *wireResponse) string {
	if r == nil || r.IncompleteDetails == nil {
		return ""
	}
	switch r.IncompleteDetails.Reason {
	case "", "max_output_tokens", "max_messages", "steered", "content_filter":
		return ""
	default:
		return codec.FinishReasonNonSafetyNote(r.IncompleteDetails.Reason)
	}
}
