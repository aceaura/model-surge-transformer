package anthropic

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// streamEncoder 把 IR 事件编成 Anthropic SSE 帧。
//
// 它跟踪已开启的块与是否已发过 message_start，因为客户端 SDK 对帧序有要求：
// message_start 必须先到，块必须成对开闭，末尾必须有 message_stop。
// 上游流被中途掐断时，Finish 要把这些缺口补齐。
type streamEncoder struct {
	started bool
	stopped bool
	// errored 表示流已用错误帧收尾。此后既不补正常终止帧，也丢弃迟到的增量：
	// 错误之后再发内容或 message_stop，客户端会把这轮当成功而存下残缺历史。
	errored    bool
	openBlocks map[int]bool
	textBlocks map[int]bool
	// indexMap 把上游块号映射为按 content_block_start 发出顺序分配的 0 基
	// 稠密客户端块号；nextClientIndex 单调递增、关块后不回收复用旧号。
	indexMap        map[int]int
	nextClientIndex int
	// toolPending 记录已开启但还没见过任何 input 增量的 tool_use 块。
	// 客户端（含官方 SDK）只从 input_json_delta 拼参数，一个 delta 都不发
	// 等于参数是空串——拼出来不是合法 JSON，关块时要补一个 "{}"。
	toolPending map[int]bool
	// toolArgs 累积各 tool_use 块已下发的入参增量。input_json_delta 一旦
	// 发出就不可改写，畸形参数（多为 max_tokens 截断）只能原样透传，
	// 关块时校验累积值并计数，由 Notes 报出——否则客户端会把一次
	// 参数损坏的调用当正常完成存进历史。
	toolArgs map[int][]byte
	// customTool marks ToolCustom (free-form input) tool blocks: Anthropic tool_use.input
	// and partial_json carry a JSON object, so streamed custom deltas are JSON-string
	// escaped and wrapped in the {"input":"..."} projection (matching non-stream ObjectInput).
	customTool           map[int]bool
	customPrefixSent     map[int]bool
	customToolDowngraded int
	// badToolArgs 是关块时判定畸形（非 JSON 对象）的工具调用数，Notes() 报出。
	badToolArgs int
	// partialArgsDowngraded 标记 messageDelta 是否因非对象 partial_json 累计值
	// 把停因降成了 max_tokens（只降一次、Notes() 报一条 downgraded 说明）。
	partialArgsDowngraded bool
	// droppedCitations 是反推失败被整条丢弃的引用数：跨协议投影来、无 Raw
	// 可透传又切不出 cited_text 的引用，encodeCitations 会跳过它们（带空
	// cited_text 上游 400）。丢弃不能静默，计数经 Notes() 报出。
	droppedCitations int
	// downgradedMediaImages / downgradedMediaFiles 是被降级为文本占位的模型
	// 产出附件数（图片单列、音频/文档/文件合列）。上游返回本协议白名单
	// （图片 + PDF）之外的媒体时 encodeBlock 会降级，判据与非流式响应扫描
	// 同源（mediaDowngraded），计数经 Notes() 报出。
	downgradedMediaImages int
	downgradedMediaFiles  int
	// emptyMedia 是因无任何可投递载荷而被 encodeBlock 整块跳过的模型产出
	// 媒体数（与降级互斥：降级有载荷、空壳没有）。判据 mediaEmptyShell 与
	// 非流式 countResponseEmptyMedia 同源，计数经 Notes() 报出。
	emptyMedia int
	// contentChannel 记「整份响应投影（ir.ResponseEvents）路径里，responses 上游
	// content 通道推理块（block_start 骨架上 ContentChannel=true）被本协议渲染成
	// 普通 thinking 块、通道 provenance 丢失」的块数。正文逐字保留，丢的只是
	// 「原始推理 vs 用户摘要」标记——与非流式 DescribeResponseContentChannelLoss
	// 同损同措辞（规则 b）。真流式路径骨架不带 ContentChannel（responses 解码器
	// 已在解码侧计数报出），故只在投影路径计数，不与解码侧重复。
	contentChannel int
	// refusalMerged 记上游响应里的拒绝正文块（block_start 骨架 Type=BlockRefusal）
	// 被本协议渲染成普通 text 块的条数。本协议没有独立 refusal 槽位（只有
	// stop_reason=refusal），encodeBlock 把正文降级成文本——正文逐字保留，丢的是
	// 「这是模型拒绝」的标记。真流式（chat/responses 解码器 slot 产出 BlockRefusal
	// 骨架）与整份响应投影（replay splitBlock 保全块型）两条路径都带 BlockRefusal，
	// 故在此统一计数；解码器侧不报此损（它忠实产出块），不会双报。与非流式
	// DescribeResponseRefusalLoss 同损同措辞（规则 b）。
	refusalMerged int
	// sawRefusalBlock 记本轮输出是否含 BlockRefusal（不随 Notes() 抽干清零）。
	// 本协议无 refusal 块槽位（降级为 text），只能靠 stop_reason=refusal 给客户端留拒绝信号。
	sawRefusalBlock bool
	// toolCallerDropped / toolRespCallerDropped 记上游响应里工具调用的两族发起方
	// provenance 标记（block_start 骨架上 ToolUse 的 caller/toolset_name 与
	// caller/namespace/async）被本协议丢弃的调用数。本协议 tool_use 只有 anthropic
	// 族 caller/toolset_name 槽位（同族保全、不计数），responses 族标记无处落故必丢。
	// 真流式（responses 解码器 slot 产出带 Responses* 的骨架）与整份响应投影（replay
	// splitBlock 浅拷贝整个 ToolUse、标记随骨架带过来）两条路径都可达；解码器侧不报
	// 此损（它忠实产出块），不会双报。判据用 codec.ToolProvenanceDropShape，与非流式
	// DescribeResponseToolProvenanceLoss 同源、措辞一致（规则 b）。
	toolCallerDropped     int
	toolRespCallerDropped int
	// blockOrder 让 Finish 按开启顺序闭合，避免 map 遍历顺序不定
	// 导致同样的输入产出不同的帧序。
	blockOrder []int
	// deferredThinking 暂缓开启异族 thinking 骨架：纯 thoughtSignature 骨架本身无正文，
	// 若立即开块又没有可写签名，客户端只会收到零增量的空壳 thinking。等真实增量
	// 到达再按原骨架补开；直到块闭合都没增量则整块丢弃并计 droppedDeferredThinking。
	deferredThinking        map[int]ir.Block
	droppedDeferredThinking int
	// text 累积各块已下发的正文。跨协议投影来的引用没有 Raw，编成
	// web_search_result_location 时 cited_text 只能在正文上按范围反推，
	// 而引用总在正文之后到达，所以必须逐块累积。
	text      map[int]string
	sentDelta bool
	// tierSent 档位回显已随 message_start 下发。
	tierSent bool
	// droppedTier 没能下发的档位回显原值：越集、或到得太晚
	// （message_delta 没有 service_tier 槽位，上游只在收尾帧报的
	// 回显送不出去）。Notes() 收尾时报出。
	droppedTier string
	// notes 是响应侧丢弃说明，累加后由 Notes 去重排序交出。
	notes []string
	// usage 累计本流交付过的用量：只服务 Notes() 的细分损耗判据
	//（音频/预测四位是 chat 专属维度，本协议 usage 没有槽位），
	// 帧渲染仍按事件原值下发，不读这份累计。
	usage ir.Usage
	// startDeliveredCacheDetails / startDeliveredGeo 记「缓存写入 TTL 明细 /
	// inference_geo 是否已随 message_start 的完整 usage 下发」。这两项官方只
	// 允许出现在 message_start（renderUsage 写），message_delta 的
	// MessageDeltaUsage 没有槽位（renderDeltaUsage 不写）。真流式它们随起始帧
	// 到达、已下发；但整份响应投影（ir.ResponseEvents）把全部用量压在
	// EvMessageDelta、起始帧不带用量，明细与地理就没有出口。Notes() 据此只在
	// 起始帧没兜住时报出，真流式不误报。
	startDeliveredCacheDetails bool
	startDeliveredGeo          bool
	// startDeliveredReasoning 记「推理分解 output_tokens_details.thinking_tokens
	// 是否已随 message_start 的完整 usage 下发」。与 TTL 明细/地理不同：官方
	// MessageDeltaUsage 也带 output_tokens_details 键，renderDeltaUsage 照写，
	// 但官方 anthropic SDK 的 accumulate_event 只从 message_start 读取
	// output_tokens_details，message_delta 里的分解不会累加进 get_final_message()。
	// 整份响应投影把推理分解压在收尾帧、起始帧不带用量时，SDK 消费者的最终消息
	// 就拿不到推理分解。Notes() 据此只在起始帧没兜住时报出，真流式不误报。
	startDeliveredReasoning bool
	// stopReason 记下本流交付过的 IR 终止原因（首个非空者为准，避免收尾兜底
	// 合成的 end_turn 覆盖真值）。只服务 Notes() 的跨族折叠判据：responses 的
	// max_messages / steered 本协议无对应值，renderStopReason 塌进 max_tokens，
	// 成因丢失要报出。帧渲染仍按事件原值下发，不读这份记录。
	stopReason ir.StopReason
	// sawModeration / sawClientMetadata 记上游流里是否到达过审核回执 / 客户端
	// 关联键值回声（chat/responses 专属响应级槽位，随 message_start /
	// message_delta 事件到达）。本协议响应两者都没有落点，到达即丢弃，Notes()
	// 收尾报出——判据与非流式 DescribeResponseClientMetaLoss 同源、措辞一致。
	sawModeration     bool
	sawClientMetadata bool
	// sawPromptCacheDiagnostics 记上游流里是否到达过提示缓存诊断回执（responses
	// 专属响应级槽位，官方 ChatCompletion 也没有）。本协议响应无落点，到达即丢，
	// Notes() 收尾报出——判据与非流式 DescribeResponseClientMetaLoss 同源、措辞一致。
	sawPromptCacheDiagnostics bool
}

// Notes 实现 codec.StreamNotes。
func (e *streamEncoder) Notes() []string {
	notes := e.notes
	if e.badToolArgs > 0 {
		notes = append(notes, ir.RawArgsPassNote(e.badToolArgs))
		// partial_json 已逐片原文透传、禁补括号改写：按 R9-03 口径补记 passed through
		// 有损说明（preserved 旧注记保留兼容既有消费方），提醒客户端不可安全执行。
		notes = append(notes, fmt.Sprintf(
			"passed through %d tool partial_json stream(s) verbatim without closing-bracket repair: the accumulated partial_json is not a valid JSON object and must not be executed as complete input",
			e.badToolArgs))
	}
	if e.customToolDowngraded > 0 {
		notes = append(notes, codec.CustomToolDowngradeNote(e.customToolDowngraded))
		e.customToolDowngraded = 0
	}
	if e.partialArgsDowngraded {
		notes = append(notes, "downgraded stop_reason to max_tokens because accumulated tool partial_json was not a valid JSON object at block close; client must not execute partial tool input as a completed tool_use")
	}
	if e.droppedCitations > 0 {
		notes = append(notes, codec.CitationResolveDropNote(e.droppedCitations))
		e.droppedCitations = 0
	}
	if e.downgradedMediaImages+e.downgradedMediaFiles > 0 {
		notes = append(notes, codec.MediaOutputDropNote(e.downgradedMediaImages, e.downgradedMediaFiles))
		e.downgradedMediaImages, e.downgradedMediaFiles = 0, 0
	}
	if e.emptyMedia > 0 {
		notes = append(notes, codec.EmptyMediaOutputDropNote(e.emptyMedia))
		e.emptyMedia = 0
	}
	if e.droppedDeferredThinking > 0 {
		notes = append(notes, codec.EmptyThinkingDropNote(e.droppedDeferredThinking))
		e.droppedDeferredThinking = 0
	}
	if e.droppedTier != "" {
		notes = append(notes, codec.TierEchoDropNote(e.droppedTier))
		e.droppedTier = ""
	}
	// 缓存 TTL 明细与 inference_geo 只能随 message_start 的完整 usage 下发；
	// message_delta 的官方 schema 没有这两个槽位。真流式它们随起始帧到达、已
	// 下发（startDelivered* 为真），不报；但整份响应投影把全部用量压在收尾帧、
	// 起始帧不带用量时，明细与地理就没有出口——与非流式分叉，按维度报出。
	var lateDims []string
	if e.usage.CacheWriteDetailsKnown && !e.startDeliveredCacheDetails {
		lateDims = append(lateDims, "cache-creation TTL details")
	}
	if e.usage.InferenceGeo != "" && !e.startDeliveredGeo {
		lateDims = append(lateDims, "inference geo")
	}
	if len(lateDims) > 0 {
		notes = append(notes, codec.StreamUsageDetailFrameNote(lateDims))
		// 抽干：报出即清，Notes() 二次调用不重复。
		e.usage.CacheWriteDetailsKnown = false
		e.usage.InferenceGeo = ""
	}
	// 推理分解 output_tokens_details.thinking_tokens：收尾帧虽照写（官方
	// MessageDeltaUsage 有该键），但官方 SDK 只从 message_start 累加它，整份
	// 响应投影起始帧不带用量时 SDK 消费者拿不到——单独按 SDK 累加语义报出，
	// 不与「schema 无槽位」的 TTL/地理混用同一措辞。报出即抽干避免二次重复。
	if e.usage.ReasoningTokens > 0 && !e.startDeliveredReasoning {
		notes = append(notes, codec.StreamReasoningBreakdownFrameNote())
		e.usage.ReasoningTokens = 0
	}
	// 跨族终止原因折叠：responses 的 max_messages / steered 本协议无对应值，
	// renderStopReason 塌进 max_tokens，成因与补救方向丢失。判据与非流式
	// EncodeResponseLossy 同源。
	notes = append(notes, codec.DescribeResponseStopReasonLoss(e.stopReason, Name)...)
	// content 通道推理标记跨族丢弃（仅整份响应投影路径计数）：正文保留、通道
	// provenance 丢失。判据与非流式 DescribeResponseContentChannelLoss 同源、
	// 措辞一致，报出即抽干避免二次重复。
	if e.contentChannel > 0 {
		notes = append(notes, codec.ContentChannelCrossFamilyNote(e.contentChannel))
		e.contentChannel = 0
	}
	// 拒绝正文跨族并进普通文本：正文保留、「这是拒绝」标记丢失。判据与非流式
	// DescribeResponseRefusalLoss 同源、措辞一致，报出即抽干避免二次重复。
	if e.refusalMerged > 0 {
		notes = append(notes, codec.ResponseRefusalMergeNote(e.refusalMerged))
		e.refusalMerged = 0
	}
	// 工具调用发起方 provenance 标记跨族丢弃：调用名与入参保留、归属标记丢失。
	// 判据与非流式 DescribeResponseToolProvenanceLoss 同源、措辞一致，报出即抽干。
	if e.toolCallerDropped > 0 {
		notes = append(notes, codec.ResponseToolCallerDropNote(e.toolCallerDropped))
		e.toolCallerDropped = 0
	}
	if e.toolRespCallerDropped > 0 {
		notes = append(notes, codec.ResponseToolRespCallerDropNote(e.toolRespCallerDropped))
		e.toolRespCallerDropped = 0
	}
	// 上游审核回执 / 客户端关联键值回声（chat/responses 专属响应级槽位）：
	// 本协议流式帧没有对应事件，到达即丢。判据与非流式
	// DescribeResponseClientMetaLoss 同源、措辞一致，报出即抽干避免二次重复。
	if e.sawModeration {
		notes = append(notes, codec.ResponseModerationDropNote())
		e.sawModeration = false
	}
	if e.sawClientMetadata {
		notes = append(notes, codec.ResponseClientMetadataDropNote())
		e.sawClientMetadata = false
	}
	// 提示缓存诊断回执（responses 专属响应级槽位）：本协议流式帧无对应事件，
	// 到达即丢。判据与非流式 DescribeResponseClientMetaLoss 同源、措辞一致。
	if e.sawPromptCacheDiagnostics {
		notes = append(notes, codec.ResponsePromptCacheDiagnosticsDropNote())
		e.sawPromptCacheDiagnostics = false
	}
	// usage 细分维度：chat 专属的音频/预测四位本协议没有槽位，聚合
	// 总量不丢，细分蒸发要报出，判据与非流式 EncodeResponseLossy 同源。
	if dims := codec.UsageDropDims(&e.usage, Name); len(dims) > 0 {
		notes = append(notes, codec.UsageDetailDropNote(dims))
		e.usage = ir.Usage{}
	}
	return codec.DedupeNotes(notes)
}

// HeartbeatFrame 实现 codec.StreamHeartbeat：本协议有自己的 ping 事件类型。
//
// 用 ping 而不是 SSE 注释：Anthropic 的客户端 SDK 按事件类型分派，
// ping 是它已知且会忽略的一类；注释帧虽然规范上也该被忽略，
// 但那是对解析器的要求，而按类型分派的实现可能压根没走到注释分支。
//
// 不置 started/stopped 也不动块状态：保活帧不参与帧序不变式，
// 它在 message_start 之前之后都合法。
//
// marshal 失败返回 nil：调用方对 nil 的处置是不发，而保活帧漏一次无后果——
// 下一个周期还会再来。
func (e *streamEncoder) HeartbeatFrame() []byte {
	frame, err := marshalFrame(evPing, streamEvent{Type: evPing})
	if err != nil {
		return nil
	}
	return frame
}

func newStreamEncoder() *streamEncoder {
	return &streamEncoder{openBlocks: map[int]bool{}, textBlocks: map[int]bool{}, toolPending: map[int]bool{},
		toolArgs: map[int][]byte{}, text: map[int]string{}, indexMap: map[int]int{}}
}

// clientIndex 返回上游块号映射后的 0 基稠密客户端块号。官方 SDK 在
// content_block_start 时按到达顺序 append 到 content，再按 event.index 索引该切片，
// 故对外发出的块号必须与开块到达序严格一致（0,1,2,...），跳过或跳跃都不能留洞。
func (e *streamEncoder) clientIndex(upstream int) (int, bool) {
	idx, ok := e.indexMap[upstream]
	return idx, ok
}

func (e *streamEncoder) assignClientIndex(upstream int) int {
	if idx, ok := e.indexMap[upstream]; ok {
		return idx
	}
	idx := e.nextClientIndex
	e.nextClientIndex++
	e.indexMap[upstream] = idx
	return idx
}

// marshalStartBlock 序列化 content_block_start 的 content_block：补齐官方
// TextBlock/ThinkingBlock/ToolUseBlock 的 required 键（空 text、空 thinking、
// 空 signature 与空 input），避免客户端在首个 delta 上做 None += str 崩溃。
// 只在键确实缺失时向末尾追加片段，不经过 map 重编码，保留原有字段顺序与字节形状；
// 同族不透明原文块（block.Raw 非空）原样透传不改动。
func marshalStartBlock(block wireBlock) (json.RawMessage, error) {
	raw, err := json.Marshal(block)
	if err != nil || len(block.Raw) > 0 || len(raw) < 2 || raw[0] != '{' {
		return raw, err
	}
	var present map[string]json.RawMessage
	if err := json.Unmarshal(raw, &present); err != nil {
		return nil, err
	}
	var add []string
	switch block.Type {
	case blockText:
		if _, ok := present["text"]; !ok {
			add = append(add, `"text":""`)
		}
	case blockThinking:
		if _, ok := present["thinking"]; !ok {
			add = append(add, `"thinking":""`)
		}
		if _, ok := present["signature"]; !ok {
			add = append(add, `"signature":""`)
		}
	case blockToolUse, blockServerToolUse:
		if _, ok := present["id"]; !ok {
			add = append(add, `"id":""`)
		}
		if _, ok := present["name"]; !ok {
			add = append(add, `"name":""`)
		}
		if _, ok := present["input"]; !ok {
			add = append(add, `"input":{}`)
		}
	}
	if len(add) == 0 {
		return raw, nil
	}
	sep := ""
	if len(present) > 0 {
		sep = ","
	}
	out := make([]byte, 0, len(raw)+len(sep)+len(strings.Join(add, ",")))
	out = append(out, raw[:len(raw)-1]...)
	out = append(out, sep...)
	out = append(out, strings.Join(add, ",")...)
	out = append(out, '}')
	return out, nil
}

func (e *streamEncoder) Encode(ev ir.Event) ([][]byte, error) {
	// message_stop 或错误帧发出后流已终态：后续迟到事件一律忽略，绝不在
	// message_stop 之后再写 content_block_delta 或 SSE error。
	if e.stopped || e.errored {
		return nil, nil
	}
	// 审核回执 / 客户端关联键值回声只随 message_start / message_delta 到达；
	// 本协议响应无对应槽位，到达即丢，记位由 Notes() 收尾报出。显式 null 的
	// moderation 不算到达（与非流式判据一致）。
	if len(ev.Moderation) > 0 && string(ev.Moderation) != "null" {
		e.sawModeration = true
	}
	if len(ev.Metadata) > 0 {
		e.sawClientMetadata = true
	}
	// 提示缓存诊断回执（responses 专属）本协议也无落点，到达即记位、收尾报出。
	if len(ev.PromptCacheDiagnostics) > 0 && string(ev.PromptCacheDiagnostics) != "null" {
		e.sawPromptCacheDiagnostics = true
	}
	switch ev.Type {
	case ir.EvMessageStart:
		return e.encodeStart(ev)

	case ir.EvBlockStart:
		// 上游可能不发 message_start（或本服务先收到块），
		// 补一个，否则客户端 SDK 会因缺少消息头而报错。
		out := e.ensureStarted(ev)
		if ev.Block != nil && ev.Block.Type == ir.BlockThinking && ev.Block.Thinking != nil &&
			ev.Block.Thinking.SignatureFrom != "" && ev.Block.Thinking.SignatureFrom != Name &&
			!e.openBlocks[ev.Index] {
			cp := *ev.Block
			t := *ev.Block.Thinking
			cp.Thinking = &t
			if e.deferredThinking == nil {
				e.deferredThinking = make(map[int]ir.Block)
			}
			e.deferredThinking[ev.Index] = cp
			return out, nil
		}
		block := wireBlock{Type: blockText}
		if ev.Block != nil {
			// 本协议白名单（图片 + PDF）之外的模型产出附件会被 encodeBlock
			// 降级为文本占位，计数经 Notes() 报出，判据与非流式响应扫描同源。
			if mediaDowngraded(*ev.Block) {
				if ev.Block.Type == ir.BlockImage {
					e.downgradedMediaImages++
				} else {
					e.downgradedMediaFiles++
				}
			}
			// 空壳媒体（无载荷）走整块跳过、不是降级，mediaDowngraded 数不到，
			// 单列计数。与非流式 countResponseEmptyMedia 判据同源。
			if mediaEmptyShell(*ev.Block) {
				e.emptyMedia++
			}
			// content 通道推理标记（ir.Thinking.ContentChannel）：responses 上游把
			// 模型内部推理原文放在 content 通道，本协议 thinking 块只有正文槽、无
			// 通道维度，正文逐字保留但 provenance 丢失。只在整份响应投影路径计数
			//（骨架带 ContentChannel）；真流式骨架不带（解码器侧已报），不会双报。
			// 与非流式 DescribeResponseContentChannelLoss 同源、措辞一致。
			if ev.Block.Type == ir.BlockThinking && ev.Block.Thinking != nil &&
				ev.Block.Thinking.ContentChannel {
				e.contentChannel++
			}
			// 拒绝正文块：本协议无独立 refusal 槽位，encodeBlock 把它降级成普通
			// text 块（正文逐字保留），「这是模型拒绝」的标记丢失。真流式与投影
			// 两条路径的 block_start 骨架都带 BlockRefusal，故在此统一计数；与非
			// 流式 DescribeResponseRefusalLoss 同源、措辞一致（规则 b）。
			if ev.Block.Type == ir.BlockRefusal {
				e.refusalMerged++
				e.sawRefusalBlock = true
			}
			// 工具调用自带的推理签名（gemini 把 thoughtSignature 挂在 functionCall
			// part 自身）本协议的 tool_use 没有承载槽位，流式增量也带不回：必然
			// 丢弃。但要与非流式 DescribeResponseToolSignatureLoss(resp, Name, false)
			// 同口径报出——否则同一份上游响应 stream:true 时推理凭据蒸发得无影
			// 无踪、stream:false 时却有说明，两条路径结论不一（判据同源，措辞一致）。
			// 只认 BlockToolUse：服务端托管工具块不在此列，与非流式判据一致。
			if ev.Block.Type == ir.BlockToolUse && ev.Block.ToolUse != nil {
				if note, drop := codec.ForeignToolSignature(
					ev.Block.ToolUse.Signature, ev.Block.ToolUse.SignatureFrom, Name, false); drop {
					e.notes = append(e.notes, note)
				}
				// 发起方 provenance 标记跨族丢弃：本协议保全 anthropic 族 caller/
				// toolset_name（同族不计数），responses 族 caller/namespace/async 无处落。
				// 判据与非流式 DescribeResponseToolProvenanceLoss 同源（共用
				// ToolProvenanceDropShape），block_start 每索引只触发一次，无需去重。
				a, r := codec.ToolProvenanceDropShape(ev.Block.ToolUse, Name)
				if a {
					e.toolCallerDropped++
				}
				if r {
					e.toolRespCallerDropped++
				}
			}
			wb, ok, err := encodeBlock(*ev.Block)
			if err != nil {
				return nil, err
			}
			if !ok {
				// 空壳跳过（见 encode_request.go 的 BlockThinking 分支）服务的是
				// 请求/响应体完整性；流式开块是它的唯一例外：thinking 块的起始
				// 快照必然正文为空、签名未到（增量随后才来），跨族骨架甚至可能
				// 不带 Thinking 子结构（如 chat 解码器产出的骨架），照跳会让后续
				// thinking_delta 无块可落。起始帧经 marshalStartBlock 写全
				// thinking/signature 空串 required 键。
				if ev.Block.Type == ir.BlockThinking &&
					(ev.Block.Thinking == nil || !ev.Block.Thinking.Redacted) {
					block = wireBlock{Type: blockThinking}
				} else {
					return out, nil
				}
			} else {
				block = wb
			}
			if ev.Block != nil {
				// 块开启时入参尚未到齐，Anthropic 要求这里是空对象，
				// 内容由后续 input_json_delta 累积。server_tool_use 的查询串
				// 走同一条通道，同款处置。
				if block.Type == blockToolUse || block.Type == blockServerToolUse {
					block.Input = json.RawMessage(`{}`)
					e.toolPending[ev.Index] = true
					e.toolArgs[ev.Index] = nil
					delete(e.customTool, ev.Index)
					delete(e.customPrefixSent, ev.Index)
					if block.Type == blockToolUse && ev.Block.Type == ir.BlockToolUse &&
						ev.Block.ToolUse != nil && ev.Block.ToolUse.Kind == ir.ToolCustom {
						if e.customTool == nil {
							e.customTool = make(map[int]bool)
						}
						e.customTool[ev.Index] = true
						e.customToolDowngraded++
					}
				}
			}
		}
		if block.Type == blockText {
			e.textBlocks[ev.Index] = true
		}
		e.open(ev.Index)
		// content_block 以原文槽位写出：不透明块的 wireBlock.Raw 要整块逐字带回，
		// 普通块经 marshalStartBlock 补齐官方 required 的 text/thinking/signature 键。
		rawBlock, err := marshalStartBlock(block)
		if err != nil {
			return nil, err
		}
		frame, err := marshalFrame(evContentBlockStart, contentBlockStartEvent{
			Type: evContentBlockStart, Index: e.assignClientIndex(ev.Index), ContentBlock: rawBlock,
		})
		if err != nil {
			return nil, err
		}
		return append(out, frame), nil

	case ir.EvTextDelta:
		// 先累积再编帧：随后的 citations_delta 要用这份文本回推偏移量。
		e.text[ev.Index] += ev.Text
		return e.encodeDelta(ev, &streamDelta{Type: deltaText, Text: ev.Text})
	case ir.EvThinkingDelta:
		return e.encodeDelta(ev, &streamDelta{Type: deltaThinking, Thinking: ev.Text})
	case ir.EvSigDelta:
		if note, drop := codec.ForeignEventSignature(ev.Text, ev.SignatureFrom, Name); drop {
			// 丢增量而不是丢整个推理块：文本部分对客户端仍然有用，
			// 只有签名是它验不了、下一轮会被上游拒收的那部分。
			e.notes = append(e.notes, note)
			return nil, nil
		}
		return e.encodeDelta(ev, &streamDelta{Type: deltaSignature, Signature: ev.Text})
	case ir.EvToolInput:
		if e.customTool[ev.Index] {
			// Escape each raw delta as JSON string content (no surrounding quotes) and
			// wrap into a single {"input":"..."} object across input_json_delta frames.
			piece := ""
			if !e.customPrefixSent[ev.Index] {
				if e.customPrefixSent == nil {
					e.customPrefixSent = make(map[int]bool)
				}
				e.customPrefixSent[ev.Index] = true
				piece = `{"input":"`
			}
			if ev.Text != "" {
				b, err := json.Marshal(ev.Text)
				if err != nil {
					return nil, err
				}
				piece += string(b[1 : len(b)-1])
			}
			if piece == "" {
				return nil, nil
			}
			e.toolArgs[ev.Index] = append(e.toolArgs[ev.Index], piece...)
			out, err := e.encodeDelta(ev, &streamDelta{Type: deltaInputJSON, PartialJSON: piece})
			delete(e.toolPending, ev.Index)
			return out, err
		}
		e.toolArgs[ev.Index] = append(e.toolArgs[ev.Index], ev.Text...)
		out, err := e.encodeDelta(ev, &streamDelta{Type: deltaInputJSON, PartialJSON: ev.Text})
		// encodeDelta 可能刚自动开启这个块（置位 pending），所以清标记
		// 必须放在它之后：见过真实增量的块不再是零增量。
		delete(e.toolPending, ev.Index)
		return out, err

	case ir.EvCitation:
		// 不走 encodeDelta 的自动开块：引用没有正文可发，为它单开一个块
		// 会让客户端多出一个空文本块。从未开启为文本块的 index 直接丢；
		// 已闭合的文本块仍按 indexMap 寻址补发，由客户端按 index 归并。
		ci, mapped := e.clientIndex(ev.Index)
		if !mapped || !e.textBlocks[ev.Index] {
			return nil, nil
		}
		// 逐条编帧：本协议的 citations_delta 一帧只带一条引用。
		// 带 Raw 的原样转出，投影来的重建；cited_text 反推不出的条目
		// 由 encodeCitations 整条丢弃，这里同步计数，Notes() 收尾报出。
		// 文本块已闭合（如 thoughtSignature 提前关块）仍可补发同 index 的 delta。
		e.droppedCitations += countUnresolvableCitations(e.text[ev.Index], ev.Citations)
		var out [][]byte
		for _, raw := range encodeCitations(e.text[ev.Index], ev.Citations) {
			frame, err := marshalFrame(evContentBlockDelta, contentBlockDeltaEvent{
				Type:  evContentBlockDelta,
				Index: ci,
				Delta: outCitationsDelta{Type: deltaCitations, Citation: raw},
			})
			if err != nil {
				return nil, err
			}
			out = append(out, frame)
		}
		return out, nil

	case ir.EvBlockStop:
		if _, ok := e.deferredThinking[ev.Index]; ok {
			delete(e.deferredThinking, ev.Index)
			e.droppedDeferredThinking++
			return nil, nil
		}
		if !e.openBlocks[ev.Index] {
			return nil, nil
		}
		return e.closeFrames(ev.Index), nil

	case ir.EvMessageDelta:
		if ev.Audio != nil {
			e.notes = append(e.notes, codec.AudioOutputDropNote())
		}
		// 官方聚合器对 message_delta.stop_reason 直接覆盖赋值：空 StopReason
		// 的进度事件只合并 usage，不发 message_delta，避免把 stop_reason 洗成 null。
		if ev.StopReason == "" || e.sentDelta {
			if ev.Usage != nil {
				ir.MergeUsage(&e.usage, *ev.Usage)
			}
			return nil, nil
		}
		// 档位也可能只在收尾帧到达（chat 系上游的后续 chunk 才带、
		// 非流式响应投影成事件时就是这样）。message_delta 没有
		// service_tier 槽位：message_start 已经带过就算了，没带过
		// 即便值集装得下也送不出去，照实报出。
		if ev.ServiceTier != "" && !e.tierSent && e.droppedTier == "" {
			e.droppedTier = ev.ServiceTier
		}
		out := e.ensureStarted(ev)
		// stop_reason 要在所有块闭合之后才发。
		out = append(out, e.closeAll()...)
		frame, err := e.messageDelta(ev)
		if err != nil {
			return nil, err
		}
		e.sentDelta = true
		return append(out, frame), nil

	case ir.EvMessageStop:
		if e.stopped {
			return nil, nil
		}
		out := e.ensureStarted(ev)
		out = append(out, e.closeAll()...)
		if !e.sentDelta {
			// 客户端要从 message_delta 拿 stop_reason 与 usage；
			// 上游没发就补一个空的，否则 SDK 拿不到终止原因。
			frame, err := e.messageDelta(ir.Event{StopReason: ir.StopEndTurn})
			if err != nil {
				return nil, err
			}
			out = append(out, frame)
			e.sentDelta = true
		}
		e.stopped = true
		frame, err := marshalFrame(evMessageStop, streamEvent{Type: evMessageStop})
		if err != nil {
			return nil, err
		}
		return append(out, frame), nil

	case ir.EvPing:
		frame, err := marshalFrame(evPing, streamEvent{Type: evPing})
		if err != nil {
			return nil, err
		}
		return [][]byte{frame}, nil

	case ir.EvError:
		// 先闭合已开的块，再发错误帧。
		//
		// 错误收尾只发 content_block_stop：不补 "{}" 参数增量、不发 message_delta、
		// 不发 message_stop，避免把半个工具参数伪装成合法空调用。
		out := e.closeOpenBlocksForError()
		e.errored = true
		// 流内错误帧与非流式 RenderErrorLossy 渲染的是同一个 {type,message} 信封、
		// 丢的是同一维 param：非流式经 RenderErrorLossy 报出，流式此前静默——同族
		// 同损却只在一条路径可见，违规则 b。这里补记同一措辞（共用 errorParamDropNote），
		// 记位由 Notes() 收尾、经 writeStreamErrorEnd 落进流水（此前流式错误收尾根本
		// 不收集 Notes()，是这条注记能否浮出的另一半前提）。
		if ev.Err != nil && ev.Err.Param != "" {
			e.notes = append(e.notes, errorParamDropNote(ev.Err.Param))
		}
		return append(out, RenderStreamError(ev.Err)...), nil

	default:
		return nil, nil
	}
}

func (e *streamEncoder) encodeStart(ev ir.Event) ([][]byte, error) {
	if e.started {
		return nil, nil
	}
	e.started = true
	// 官方 message_start 的 message 对象是完整 Message 形状：type/content/
	// stop_reason/stop_sequence 四键恒在（content 空数组、两个 stop 键显式
	// null），严格 SDK 按必填字段反序列化，缺键会在第一帧就解析失败。
	msg := &streamMsg{
		Type: "message", ID: ev.MessageID, Model: ev.Model, Role: string(ir.RoleAssistant),
		Content: []json.RawMessage{},
	}
	// 实际执行档位回显：官方置于 usage.service_tier（message_start 的完整
	// usage 里），不是 message 顶层。同族原值下发，跨族按回显值集翻译；装不下的
	// 丢弃，Notes() 报出——这一维决定计费，无声丢掉会让客户端按自己
	// 点的档位对账。tierEcho 暂存待写入 usage 的值（renderUsage 会整体覆盖
	// msg.Usage，故必须在其后再落档位）。
	var tierEcho string
	if ev.ServiceTier != "" {
		if tier, ok := codec.MapServiceTierEcho(ev.ServiceTier, Name); ok {
			tierEcho = tier
			e.tierSent = true
		} else {
			e.droppedTier = ev.ServiceTier
		}
	}
	if msg.ID == "" {
		msg.ID = "msg_unknown"
	}
	// container 是本家维度，直接下发。
	msg.Container = encodeContainerInfo(ev.Container)
	// 请求级诊断回执是本家维度（官方随 message_start 的完整 Message 下发），
	// 同族直接回写；跨族客户端的入站编码器没有这个槽位，由各自的 Notes() 报出。
	msg.Diagnostics = ev.AnthropicDiagnostics
	// 模型音频输出（chat 非流式投影而来）没有本协议槽位：丢弃并报出。
	if ev.Audio != nil {
		e.notes = append(e.notes, codec.AudioOutputDropNote())
	}
	if ev.Usage != nil {
		ir.MergeUsage(&e.usage, *ev.Usage)
		msg.Usage = renderUsage(*ev.Usage)
		// renderUsage 把缓存 TTL 明细（仅明细已知时）与 inference_geo 写进
		// message_start：记下它们是否已在这里落地，Notes() 据此判断收尾帧
		// 带来的同类明细是否还有别的出口。
		if ev.Usage.CacheWriteDetailsKnown {
			e.startDeliveredCacheDetails = true
		}
		if ev.Usage.InferenceGeo != "" {
			e.startDeliveredGeo = true
		}
		// 推理分解随起始帧落地：renderUsage 在 ReasoningTokens>0 时写
		// output_tokens_details，SDK 从 message_start 读得到，记下不报。
		if ev.Usage.ReasoningTokens > 0 {
			e.startDeliveredReasoning = true
		}
	}
	// usage 就位后再写档位回显（renderUsage 会整体覆盖 msg.Usage）。
	msg.Usage.ServiceTier = tierEcho
	frame, err := marshalFrame(evMessageStart, streamEvent{Type: evMessageStart, Message: msg})
	if err != nil {
		return nil, err
	}
	return [][]byte{frame}, nil
}

// ensureStarted 在 message_start 缺失时补发一帧。
func (e *streamEncoder) ensureStarted(ev ir.Event) [][]byte {
	if e.started {
		return nil
	}
	out, err := e.encodeStart(ir.Event{Type: ir.EvMessageStart, MessageID: ev.MessageID, Model: ev.Model})
	if err != nil {
		return nil
	}
	return out
}

// encodeDelta 发一个块内增量；块未开启时先补 content_block_start，
// 否则客户端会收到指向不存在块的 delta。
func (e *streamEncoder) encodeDelta(ev ir.Event, delta *streamDelta) ([][]byte, error) {
	var out [][]byte
	if saved, ok := e.deferredThinking[ev.Index]; ok {
		delete(e.deferredThinking, ev.Index)
		opened, err := e.Encode(ir.Event{Type: ir.EvBlockStart, Index: ev.Index, Block: &saved})
		if err != nil {
			return nil, err
		}
		out = append(out, opened...)
	}
	if !e.openBlocks[ev.Index] {
		opened, err := e.Encode(ir.Event{
			Type:  ir.EvBlockStart,
			Index: ev.Index,
			Block: &ir.Block{Type: blockTypeForDelta(ev.Type)},
		})
		if err != nil {
			return nil, err
		}
		out = append(out, opened...)
	}
	// 块既已真正开启，暂缓条目即失效：上面按原骨架补开的递归 Encode 会因异族签名
	// 再次暂缓（saved 仍带 SignatureFrom），若不清理，EvBlockStop 会误判该块为纯壳
	// 而吞掉 content_block_stop，导致块重叠、stop 乱序。纯壳路径不经 encodeDelta
	// （异族 signature_delta 先被丢弃），故此处清理不影响整块丢弃语义。
	if e.openBlocks[ev.Index] {
		delete(e.deferredThinking, ev.Index)
	}
	ci, mapped := e.clientIndex(ev.Index)
	if !mapped {
		// 自动开块因空壳等原因被跳过时，不能发指向不存在客户端块的 delta。
		return out, nil
	}
	var payload any
	switch delta.Type {
	case deltaText:
		payload = outTextDelta{Type: deltaText, Text: delta.Text}
	case deltaInputJSON:
		payload = outInputJSONDelta{Type: deltaInputJSON, PartialJSON: delta.PartialJSON}
	case deltaThinking:
		payload = outThinkingDelta{Type: deltaThinking, Thinking: delta.Thinking}
	case deltaSignature:
		payload = outSignatureDelta{Type: deltaSignature, Signature: delta.Signature}
	default:
		payload = delta
	}
	frame, err := marshalFrame(evContentBlockDelta, contentBlockDeltaEvent{
		Type: evContentBlockDelta, Index: ci, Delta: payload,
	})
	if err != nil {
		return nil, err
	}
	return append(out, frame), nil
}

func blockTypeForDelta(t ir.EventType) ir.BlockType {
	switch t {
	case ir.EvThinkingDelta, ir.EvSigDelta:
		return ir.BlockThinking
	case ir.EvToolInput:
		return ir.BlockToolUse
	default:
		return ir.BlockText
	}
}

func (e *streamEncoder) messageDelta(ev ir.Event) ([]byte, error) {
	// 首个非空终止原因为准：真值随 EvMessageDelta 到达一次，收尾兜底合成的
	// end_turn（ensureStopped 那一支）不该覆盖它。
	sr := ev.StopReason
	// Chat 原生拒答常配 finish_reason="stop"（Vercel：refusal 才是终止原因）。本协议
	// 已把 BlockRefusal 降级为普通 text 块，若仍报 end_turn 客户端将无法区分拒答与正常作答。
	if e.sawRefusalBlock && (sr == "" || sr == ir.StopEndTurn) {
		sr = ir.StopContentFilter
	}
	if sr != "" && e.stopReason == "" {
		e.stopReason = sr
	}
	seq := ev.StopSequence
	// R9-03：已发出的 partial_json 增量不可改写，也不补括号追发；关块累计非
	// JSON 对象时（截断/非对象载荷），把停因降为 max_tokens，防止客户端拿
	// tool_use / end_turn 当正常完成直接执行残缺工具。closeAll 已先跑过，故
	// badToolArgs 已计入本次 closeAll 闭合的未关块。
	if e.badToolArgs > 0 && renderStopReason(sr) != "max_tokens" {
		sr = ir.StopMaxTokens
		seq = ""
		e.partialArgsDowngraded = true
	}
	out := messageDeltaEvent{
		Type: evMessageDelta,
		Delta: &streamDelta{
			StopReason: renderStopReason(sr),
			// 走同一个采纳判据：兜底成 end_turn 的那一支不该带着序列，
			// 而兜底发生在下面几行，所以这里先按原始终止原因判。
			StopSequence: adoptStopSequence(sr, seq),
			Container:    encodeContainerInfo(ev.Container),
			StopDetails:  encodeStopDetails(ev.StopDetails),
		},
		// 上下文编辑回执是本家维度（官方随 message_delta 帧顶层下发），同族直接
		// 回写；跨族客户端的入站编码器没有这个槽位，由各自的 Notes() 报出。
		ContextManagement: ev.AnthropicContextManagement,
	}
	if out.Delta.StopReason == "" {
		out.Delta.StopReason = "end_turn"
	}
	u := wireMessageDeltaUsage{OutputTokens: e.usage.OutputTokens}
	if ev.Usage != nil {
		ir.MergeUsage(&e.usage, *ev.Usage)
		u = renderDeltaUsage(*ev.Usage)
	}
	// 上游 message_delta 显式上报了 0 的提示计数键补写指针 0（renderDeltaUsage
	// 省略了零值）；未上报的键保持 nil，绝不由聚合值合成 0。
	if ev.DeltaPromptUsageMask&ir.PromptDeltaInputTokens != 0 && u.InputTokens == nil {
		zero := int64(0)
		u.InputTokens = &zero
	}
	if ev.DeltaPromptUsageMask&ir.PromptDeltaCacheRead != 0 && u.CacheReadInputTokens == nil {
		zero := int64(0)
		u.CacheReadInputTokens = &zero
	}
	if ev.DeltaPromptUsageMask&ir.PromptDeltaCacheWrite != 0 && u.CacheCreationInputTokens == nil {
		zero := int64(0)
		u.CacheCreationInputTokens = &zero
	}
	out.Usage = &u
	return marshalFrame(evMessageDelta, out)
}

func (e *streamEncoder) open(index int) {
	if !e.openBlocks[index] {
		e.blockOrder = append(e.blockOrder, index)
	}
	e.openBlocks[index] = true
}

func (e *streamEncoder) close(index int) {
	delete(e.openBlocks, index)
}

// closeAll 按开启顺序闭合仍开着的块。
// closeOpenBlocksForError 仅闭合仍打开的块并清理工具追踪状态，不补任何参数增量。
func (e *streamEncoder) dropDeferredThinking() {
	for idx := range e.deferredThinking {
		delete(e.deferredThinking, idx)
		e.droppedDeferredThinking++
	}
}

func (e *streamEncoder) closeOpenBlocksForError() [][]byte {
	e.dropDeferredThinking()
	var out [][]byte
	for _, idx := range e.blockOrder {
		if !e.openBlocks[idx] {
			continue
		}
		ci, mapped := e.clientIndex(idx)
		e.close(idx)
		delete(e.toolPending, idx)
		delete(e.toolArgs, idx)
		if !mapped {
			continue
		}
		if frame, err := marshalFrame(evContentBlockStop, contentBlockStopEvent{
			Type: evContentBlockStop, Index: ci,
		}); err == nil {
			out = append(out, frame)
		}
	}
	return out
}

func (e *streamEncoder) closeAll() [][]byte {
	var out [][]byte
	e.dropDeferredThinking()
	for _, idx := range e.blockOrder {
		if !e.openBlocks[idx] {
			continue
		}
		out = append(out, e.closeFrames(idx)...)
	}
	return out
}

// closeFrames 闭合一个块。零增量的 tool_use 块先补一个 "{}" delta：
// 客户端只从 input_json_delta 拼参数，没补的话拼出空串而非合法 JSON
// （sub2api 同款：clients assemble tool input exclusively from deltas）。
func (e *streamEncoder) closeFrames(index int) [][]byte {
	ci, mapped := e.clientIndex(index)
	if !mapped {
		return nil
	}
	var out [][]byte
	if e.customTool[index] {
		delete(e.customTool, index)
		tail := `"}`
		if !e.customPrefixSent[index] {
			// Empty custom input (no non-empty delta arrived): emit complete object once.
			tail = `{"input":""}`
		}
		delete(e.customPrefixSent, index)
		e.toolArgs[index] = append(e.toolArgs[index], tail...)
		delete(e.toolPending, index)
		if frame, err := marshalFrame(evContentBlockDelta, contentBlockDeltaEvent{
			Type:  evContentBlockDelta,
			Index: ci,
			Delta: outInputJSONDelta{Type: deltaInputJSON, PartialJSON: tail},
		}); err == nil {
			out = append(out, frame)
		}
	}
	e.finishToolArgs(index)
	if e.toolPending[index] {
		delete(e.toolPending, index)
		if frame, err := marshalFrame(evContentBlockDelta, contentBlockDeltaEvent{
			Type:  evContentBlockDelta,
			Index: ci,
			Delta: outInputJSONDelta{Type: deltaInputJSON, PartialJSON: "{}"},
		}); err == nil {
			out = append(out, frame)
		}
	}
	e.close(index)
	frame, err := marshalFrame(evContentBlockStop, contentBlockStopEvent{
		Type: evContentBlockStop, Index: ci,
	})
	if err != nil {
		return out
	}
	return append(out, frame)
}

// finishToolArgs 在关块时校验累积的入参。增量已发出、改写不了，
// 畸形的只能计数报出（RawArgsPassNote），让客户端知道这次调用的参数
// 不能安全执行，而不是看起来以空对象正常完成。
func (e *streamEncoder) finishToolArgs(index int) {
	raw, ok := e.toolArgs[index]
	if !ok {
		return
	}
	delete(e.toolArgs, index)
	if _, valid := ir.NormalizeToolInput(raw); !valid {
		e.badToolArgs++
	}
}

// Finish 补齐流：闭合未关的块，补 message_delta 与 message_stop。
// 上游中途断流后必须调用，否则客户端会一直等一个不会来的结束帧。
//
// 已用错误帧收尾时什么都不补：错误帧本身就是终止，再补 message_stop
// 会让客户端以为这轮正常结束。
func (e *streamEncoder) Finish() [][]byte {
	if e.stopped || e.errored {
		return nil
	}
	out, err := e.Encode(ir.Event{Type: ir.EvMessageStop})
	if err != nil {
		return nil
	}
	return out
}

// EncodeResponse 编非流式响应体。
func EncodeResponse(resp *ir.Response) ([]byte, error) {
	if resp == nil {
		return nil, nil
	}
	sr := resp.StopReason
	for _, b := range resp.Content {
		if b.Type == ir.BlockRefusal {
			if sr == "" || sr == ir.StopEndTurn {
				sr = ir.StopContentFilter
			}
			break
		}
	}
	w := wireResponse{
		ID:           resp.ID,
		Type:         "message",
		Role:         string(ir.RoleAssistant),
		Model:        resp.Model,
		StopReason:   renderStopReason(sr),
		StopSequence: adoptStopSequence(sr, resp.StopSequence),
		StopDetails:  encodeStopDetails(resp.StopDetails),
		Usage:        renderUsage(resp.Usage),
		Container:    encodeContainerInfo(resp.Container),
		// 请求级诊断回执同族原样回写（跨族到不了这里——别的入站编码器没有这个
		// 槽位，丢弃由 DescribeResponseClientMetaLoss 报出）。
		Diagnostics: resp.AnthropicDiagnostics,
		// 上下文编辑回执同族原样回写（跨族到不了这里——别的入站编码器没有这个
		// 槽位，丢弃由各自的响应侧有损诊断报出）。
		ContextManagement: resp.AnthropicContextManagement,
	}
	// 实际执行档位回显：官方置于 usage.service_tier，不是 Message 顶层。
	// 跨族按回显值集翻译，装不下的（OpenAI 系的 flex/scale/fast/ultrafast
	// 等）丢弃，由 DescribeResponseTierLoss 报出。
	if tier, ok := codec.MapServiceTierEcho(resp.ServiceTier, Name); ok {
		w.Usage.ServiceTier = tier
	}
	if w.ID == "" {
		w.ID = "msg_unknown"
	}
	if w.StopReason == "" {
		w.StopReason = "end_turn"
	}
	blocks := make([]wireBlock, 0, len(resp.Content))
	toolSeq := 0
	for _, b := range resp.Content {
		// 非流式响应侧兜底：上游（如 responses function_call 省略/置空 name）
		// 投影出的 tool_use 可能缺 name/id，而 Anthropic tool_use 两者皆必填，
		// wireBlock 的 omitempty 会把空值吞掉。只改本地浅拷贝，不动共享 encodeBlock
		// 的请求与流式路径；与同族 DecodeResponseLossy 的 unknown_tool 补名纪律一致。
		if b.Type == ir.BlockToolUse && b.ToolUse != nil {
			toolSeq++
			if b.ToolUse.Name == "" || b.ToolUse.ID == "" {
				bc := b
				tu := *b.ToolUse
				if tu.Name == "" {
					tu.Name = "unknown_tool"
				}
				if tu.ID == "" {
					tu.ID = codec.SynthToolID(w.ID, tu.Name, toolSeq)
				}
				bc.ToolUse = &tu
				b = bc
			}
		}
		wb, ok, err := encodeBlock(b)
		if err != nil {
			return nil, err
		}
		if ok {
			blocks = append(blocks, wb)
		}
	}
	// Content 是 RawMessage 槽位（解码侧逐块拆原文用），这里把块数组整体 marshal
	// 进去：不透明块的 wireBlock.Raw 经其 MarshalJSON 逐字嵌入，其余按字段序列化。
	content, err := json.Marshal(blocks)
	if err != nil {
		return nil, err
	}
	w.Content = content
	return json.Marshal(w)
}

// RenderError 编非流式错误响应。
func RenderError(err *ir.Error) (int, []byte) {
	status, body, _ := RenderErrorLossy(err)
	return status, body
}

// errorParamDropNote 是「anthropic 错误信封丢弃 param 维度」这条说明的唯一措辞
// 来源：非流式 RenderErrorLossy 与流式 EvError 收尾共用同一函数，保证规则 b 的
// 同损同措辞——两条路径渲染的是同一个 {type,message} 信封、丢的是同一维，说明
// 必须逐字一致，否则同一丢弃会因走流式还是非流式而措辞漂移。
func errorParamDropNote(param string) string {
	return "dropped error param " + param + " (anthropic error envelope has no param field)"
}

// RenderErrorLossy 与 RenderError 编出同样的字节，另外报告丢掉的维度。
//
// 本协议的错误信封只有 {type,message} 两个位，上游给的 param 无处安放。
// 这条要记进 lossy：它确实丢了信息，且只在上游真的给了 param 时才出现，
// 指向性成立——与「补块闭合帧」那种恒定发生、不丢信息的动作不同。
func RenderErrorLossy(err *ir.Error) (int, []byte, []string) {
	status, env := errorEnvelope(err)
	var notes []string
	if err != nil && err.Param != "" {
		notes = append(notes, errorParamDropNote(err.Param))
	}
	body, marshalErr := json.Marshal(env)
	if marshalErr != nil {
		return status, []byte(`{"type":"error","error":{"type":"api_error","message":"internal error"}}`), notes
	}
	return status, body, notes
}

// RenderStreamError 编流内错误帧。此时 HTTP 200 已写出，状态码不可再改，
// 错误只能作为流内的 error 事件表达。
func RenderStreamError(err *ir.Error) [][]byte {
	_, env := errorEnvelope(err)
	frame, marshalErr := marshalFrame(evError, streamEvent{Type: evError, Error: &env.Error})
	if marshalErr != nil {
		return nil
	}
	return [][]byte{frame}
}

func errorEnvelope(err *ir.Error) (int, wireErrorEnvelope) {
	if err == nil {
		err = ir.NewError(ir.ErrInternal, 500, "", "unknown error")
	}
	status := err.StatusCode
	if status < 400 {
		// HTTP 状态默认走跨协议统一的 StatusForKind（TestKindStatusIsConsistentAcrossInbound
		// 守卫同 Kind 跨协议一致），上游明确给过 529/502/503 时上面已原样保留；
		// 过载语义同时由 error.type="overloaded_error" 精确传达。
		status = codec.StatusForKind(err.Kind)
	}
	typ := reconcileAnthropicErrorType(anthropicErrorType(err), status)
	return status, wireErrorEnvelope{
		Type:  "error",
		Error: wireError{Type: typ, Message: err.Message},
	}
}

// anthropicClientErrorTypes 是 error.type 九值封闭集中属 4xx 客户端责任类的成员；
// 其余三个（api_error / timeout_error / overloaded_error）属 5xx 上游责任类。
// 不校验类别会出现 HTTP 500 配 rate_limit_error 这类自相矛盾的信封：客户端按
// HTTP 状态走重试、按 error.type 走限流冷却，两套处置互相打架。
var anthropicClientErrorTypes = map[string]bool{
	"invalid_request_error": true, "authentication_error": true, "permission_error": true,
	"not_found_error": true, "rate_limit_error": true, "billing_error": true,
}

// reconcileAnthropicErrorType 保证 error.type 与渲染出的 HTTP 状态码同属 4xx 或
// 5xx 类；发生冲突时以 status 派生同族类型。type 仍恒为官方九值之一。
func reconcileAnthropicErrorType(typ string, status int) string {
	isClientType := anthropicClientErrorTypes[typ]
	if status >= 500 && isClientType {
		switch status {
		case 504:
			return "timeout_error"
		case 529:
			return "overloaded_error"
		default:
			return "api_error"
		}
	}
	if status >= 400 && status < 500 && !isClientType {
		switch status {
		case 401:
			return "authentication_error"
		case 403:
			return "permission_error"
		case 404:
			return "not_found_error"
		case 429:
			return "rate_limit_error"
		default:
			return "invalid_request_error"
		}
	}
	return typ
}

// anthropicErrorTypes 是官方 anthropic==0.105.2 ErrorType 的 9 值封闭 Literal
// （types/shared/error_type.py）。只有落在这个集合里的 err.Code 才能直接写进
// error.type（或原值保真），其余一律按 Kind 映射，绝不把上游内部 code 写进 type。
var anthropicErrorTypes = map[string]bool{
	"invalid_request_error": true, "authentication_error": true, "permission_error": true,
	"not_found_error": true, "rate_limit_error": true, "timeout_error": true,
	"overloaded_error": true, "api_error": true, "billing_error": true,
}

// anthropicErrorType 按 §20.6.5 映射 error.type：先保真合法 9 值 err.Code，
// 再按 Kind / StatusCode / overloaded 特判（修复 overloaded_error 退化为 api_error）。
func anthropicErrorType(err *ir.Error) string {
	if anthropicErrorTypes[err.Code] {
		return err.Code
	}
	switch err.Kind {
	case ir.ErrAuth:
		if err.StatusCode == 403 {
			return "permission_error"
		}
	case ir.ErrTimeout:
		return "timeout_error"
	case ir.ErrUpstream:
		if err.StatusCode == 529 {
			return "overloaded_error"
		}
		return "api_error"
	}
	return errorTypeForKind(err.Kind)
}

// errorTypeForKind 用 Anthropic 的错误类型名兜底，让客户端 SDK 能按自己的
// 分类处理，而不是看到一个陌生字符串。
func errorTypeForKind(kind ir.ErrorKind) string {
	switch kind {
	case ir.ErrInvalidRequest, ir.ErrContextExceeded, ir.ErrContentFilter:
		return "invalid_request_error"
	case ir.ErrAuth:
		return "authentication_error"
	case ir.ErrNotFound:
		return "not_found_error"
	case ir.ErrRateLimit:
		return "rate_limit_error"
	case ir.ErrTimeout:
		return "timeout_error"
	case ir.ErrUpstream:
		return "api_error"
	default:
		return "api_error"
	}
}

func renderUsage(u ir.Usage) wireUsage {
	out := wireUsage{
		InputTokens:              u.InputTokens,
		OutputTokens:             u.OutputTokens,
		CacheReadInputTokens:     u.CacheReadTokens,
		CacheCreationInputTokens: u.CacheWriteTokens,
	}
	// TTL 明细只在「已知」时写出：异族来源没这个维度，凭总量拆不出
	// 5m/1h 各占多少，伪造一个全零对象等于谎报「明细已知且都是零」。
	if u.CacheWriteDetailsKnown {
		out.CacheCreation = &wireCacheCreationUsage{
			Ephemeral5mInputTokens: u.CacheWrite5mTokens,
			Ephemeral1hInputTokens: u.CacheWrite1hTokens,
		}
	}
	// 托管工具次数与推理区域是 anthropic 专属回执：同族往返原样带回，
	// 异族来源给不出非零值，这里自然不写。
	if u.WebSearchRequests > 0 || u.WebFetchRequests > 0 {
		out.ServerToolUse = &wireServerToolUsage{
			WebSearchRequests: u.WebSearchRequests,
			WebFetchRequests:  u.WebFetchRequests,
		}
	}
	// 推理分解仅在 IR 有非零值时写出：异族来源给不出（chat/responses 解码
	// 填了 ReasoningTokens，同族 anthropic 解码也填），无值时不伪造全零对象。
	if u.ReasoningTokens > 0 {
		out.OutputTokensDetails = &wireOutputTokensDetails{ThinkingTokens: u.ReasoningTokens}
	}
	out.InferenceGeo = u.InferenceGeo
	// beta 迭代用量细分原文回写：同族往返逐字带回，异族来源给不出非空值，
	// omitempty 自然不写。
	out.Iterations = u.Iterations
	return out
}

// renderDeltaUsage 编 message_delta 的专用 usage。官方 MessageDeltaUsage
// 没有 cache_creation 对象与 inference_geo，这里不编——编了就是往帧里写
// 官方 schema 没有的键（同族非流式→流式转换必然触发：聚合 usage 带着
// 明细整体落进 EvMessageDelta）。明细与地理回显由 message_start 与
// 非流式响应承担，delta 帧不丢可送达的信息。
func renderDeltaUsage(u ir.Usage) wireMessageDeltaUsage {
	out := wireMessageDeltaUsage{
		OutputTokens: u.OutputTokens,
	}
	if u.InputTokens != 0 {
		v := u.InputTokens
		out.InputTokens = &v
	}
	if u.CacheReadTokens != 0 {
		v := u.CacheReadTokens
		out.CacheReadInputTokens = &v
	}
	if u.CacheWriteTokens != 0 {
		v := u.CacheWriteTokens
		out.CacheCreationInputTokens = &v
	}
	if u.WebSearchRequests > 0 || u.WebFetchRequests > 0 {
		out.ServerToolUse = &wireServerToolUsage{
			WebSearchRequests: u.WebSearchRequests,
			WebFetchRequests:  u.WebFetchRequests,
		}
	}
	// output_tokens_details 是官方 MessageDeltaUsage 也带的键（与完整 Usage
	// 同形），故 delta 帧同样写出：同族非流式→流式聚合路径把推理分解整体落进
	// EvMessageDelta 时，收尾帧要能带回，否则客户端流式拿不到推理占比。
	if u.ReasoningTokens > 0 {
		out.OutputTokensDetails = &wireOutputTokensDetails{ThinkingTokens: u.ReasoningTokens}
	}
	// iterations 是「delta 帧不写完整 Usage 专属键」的例外：官方 beta
	// MessageDeltaUsage 与完整 usage 同形也带它，原文回写。
	out.Iterations = u.Iterations
	return out
}

// encodeStopDetails 拒绝分类回写。type 恒 "refusal"（官方该对象只在这一档
// 出现）；空字段省略——上游显式 null 与缺省语义相同，IR 不保留二者之别。
func encodeStopDetails(sd *ir.StopDetails) *wireStopDetails {
	if sd == nil {
		return nil
	}
	return &wireStopDetails{
		Type:        "refusal",
		Category:    rawStringOrNil(sd.Category),
		Explanation: rawStringOrNil(sd.Explanation),
	}
}

func rawStringOrNil(s string) json.RawMessage {
	if s == "" {
		return nil
	}
	b, _ := json.Marshal(s)
	return b
}

// marshalFrame 编一帧 SSE。payload 收 any：绝大多数帧是 streamEvent，
// message_delta 用官方的专用 usage 形状（messageDeltaEvent）。
func marshalFrame(event string, payload any) ([]byte, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return codec.EncodeFrame(event, data), nil
}
