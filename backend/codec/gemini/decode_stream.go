package gemini

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/codec/ratelimit"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// streamDecoder 把 alt=sse 的帧序列解成 IR 事件。
//
// 本协议的流式模型是「每帧一个完整响应对象」，帧内的 parts 是隐式续写，
// 既没有块生命周期也没有终止标记。所以这里要做三件事：
// 按 part 种类变化切出块边界、为函数调用合成调用 id、在流结束时补终止事件。
type streamDecoder struct {
	started bool
	done    bool
	// irHalted / errEmitted 实现 EvError 外部输出锁。
	irHalted        bool
	errEmitted      bool
	sawBusinessStop bool
	terminal        ir.TerminalInfo

	// current 是当前开着的块。本协议的 parts 没有索引，
	// 只能靠「种类是否变化」判断该续写还是该另起一块。
	current   *openBlock
	nextIndex int
	// curThoughtSigSeen 标记当前思考块是否已发出过 EvSigDelta：一个签名归属
	// 原 part，相邻第二个带签名/新文本的 thought part 必须另起块，不能把两个
	// thoughtSignature 密文拼进同一个 BlockThinking（回放上游报 400 签名损坏）。
	curThoughtSigSeen bool
	// seenCallIDs 存已下发经典调用的规范签名（id+name+规范化args），
	// 仅跨帧同签名重复视为累计快照重发；同帧并行或异参同名复用 id 不能丢。
	seenCallIDs map[string]struct{}
	usedToolIDs map[string]struct{}
	messageID   string
	// model 记上游回显的 modelVersion。与 messageID 同属晚到身份：首帧可能
	// 只带 usageMetadata（无 responseId/modelVersion），到后续帧才出现。逐帧
	// 非空覆盖，经终止 EvMessageDelta 带回聚合器（两处都收），避免首帧缺身份
	// 时 EvMessageStart 只发一次就定格成空 model。
	model       string
	callCounter int
	// partialStack 保存当前尚未闭合的 progressive functionCall 槽位（按顺序块
	// 模型通常 0 或 1 个；新开有名 progressive 块前先收口旧槽位避免块交错）。
	partialStack []*partialToolSlot
	// sawUsableTool 记录本次流里有没有名字非空的函数调用块：MALFORMED_*
	// 只有带着可用工具块时才是「该执行工具」的正常回合，否则是上游坏回合。
	sawUsableTool bool
	// sawCandidateOutput 记录候选是否已产出过非空 parts。promptFeedback.blockReason
	// 只有在候选始终无输出时才是「输入侧整轮拦截」，否则可能只是候选附带的评级。
	sawCandidateOutput bool
	// malformedReason 记录候选 0 最近一次非空 finishReason 若为 MALFORMED_* 时的原值。
	malformedReason    string
	malformedFinishMsg string

	stopReason ir.StopReason
	usage      *ir.Usage
	usageWire  wireUsage
	// serviceTier 记上游回显的实际执行档位（随 usageMetadata 到达，通常只在
	// 收尾帧带一次）。非空覆盖，经终止 EvMessageDelta 带回，与非流式同口径。
	serviceTier string
	// notes 记录改写说明，走响应侧诊断通道。
	notes []string
	// droppedCandIdx 记录见过的非零候选索引集合：按不同索引计丢掉的路数
	//（稀疏 index 如只有 0 与 3 只丢 1 路，不按最大 index 虚报），且仍只在
	// Notes() 汇总一条说明——逐帧生成会让一个流报出好几条不同数字的说明。
	// 与 chat 流式解码器 droppedCandIdx 同口径（r287tc）。
	droppedCandIdx map[int]bool
	// droppedBadFrames 外层 JSON 都解不开的坏帧计数：结构损坏而非内容损坏，
	// 跳过续流（SSE 以事件边界自同步，坏一帧不污染后续帧），经 Notes() 报出。
	droppedBadFrames int
	// emittedText 累积已下发的正文（不含 thought）：累计式上游每帧重发
	// 全部文本，按前缀比对只放行新增后缀（判据与取舍见 CumulativeTextNote）。
	emittedText strings.Builder
	// cumulativeFrames / rewoundFrames / nulParts 分别计累计帧、重复回退帧
	// 与含 NUL 的文本 part，经 Notes() 报出。
	cumulativeFrames int
	rewoundFrames    int
	nulParts         int
	// droppedUnknownParts 计未建模种类的 part（executableCode 之类），
	// unknownPartKinds 收其字段名，经 Notes() 报出——静默跳过会让客户端
	// 分不出「模型没产这类内容」与「产了被丢了」。
	droppedUnknownParts int
	unknownPartKinds    map[string]bool
	// droppedPartAux 记「已知内容会被转发、却并列携带未建模附属键」的 part：
	// 按 (part 序号 + 键集) 跨帧去重（累计式上游每帧重发同一 part），partAuxKinds
	// 收其键名，经 Notes() 报出（DroppedPartAuxiliaryKeysNote）。与 droppedUnknownParts
	// 分账：那条是整 part 无任何已知内容的纯未知种类，这条是已知内容之外被丢的附带
	// 元数据键（speechMetadata/partMetadata/audioTranscription 等）。
	droppedPartAux map[string]bool
	partAuxKinds   map[string]bool
	// textIndex/sawText 记最近一个文本块的索引：来源标注（grounding/citation）
	// 在候选级到达，要挂到已开的文本块上（ir.Block.Citations 绑块），聚合器按
	// EvCitation 的 Index 找块累加。没开过文本块时挂不上，计入 droppedCitations。
	textIndex int
	sawText   bool
	// droppedCitations 计无处安放（候选无文本块）的来源标注数，经 Notes() 报出。
	droppedCitations int
	emittedCiteURLs  map[string]bool
	// droppedLogprobs 计携带 logprobsResult 的候选数：逐 token 对数概率没有 IR
	// 槽位，与 chat/responses 解码器同款处置（探测存在性→计数→LogProbsDropNote）。
	droppedLogprobs int
	// droppedModalityDetails 计 usageMetadata 里无法归一进 IR 模态槽位的按模态
	// token 明细条数（VIDEO 两侧、输出侧 IMAGE、缓存与工具用量的模态细分），
	// 经 Notes() 报出——与 droppedLogprobs 同款「给了但 IR 无槽位」处置。
	droppedModalityDetails int
	// droppedSafetyRatings 计候选携带的按类别内容安全评级条数（官方
	// Candidate.safetyRatings，Output only）：IR 无结构化安全评级槽位，与
	// droppedLogprobs 同款处置，经 Notes() 报出。
	droppedSafetyRatings int
	// droppedPromptSafetyRatings 计 promptFeedback 携带的 **prompt 级** 按类别内容
	// 安全评级条数（官方 PromptFeedback.safetyRatings）：与 droppedSafetyRatings 同维
	// 异源（评的是用户输入而非输出候选），故独立计数、用 PromptSafetyRatingsDropNote 的
	// prompt 专属措辞报出，不与候选级混账（共用候选措辞会把 prompt 误说成 candidate）。
	droppedPromptSafetyRatings int
	// droppedCitationLicenses 计引用来源携带的 license 字段条数（官方
	// CitationSource.license）：candidateCitations 只把 URI 映进 ir.Citation，license
	// 无 IR 槽位被静默丢弃，故独立计数经 Notes() 报出（CitationLicenseDropNote）。
	droppedCitationLicenses int
	// droppedCitationPublicationDates 计引用来源携带的 publicationDate 字段条数
	//（官方 CitationSource.publicationDate，GoogleTypeDate）：与 license 同维，
	// ir.Citation 无出版日期槽位，此前未建模被静默吞掉，故独立计数经 Notes() 报出
	//（CitationPublicationDateDropNote）。空壳 {} 不算载荷（见 countCitationPublicationDates）。
	droppedCitationPublicationDates int
	// droppedGroundingSearch 记携带 Google Search 检索回执（webSearchQueries /
	// searchEntryPoint）的候选索引集合：二者无 IR 槽位，探测真载荷后按候选索引
	// 跨帧去重计数经 Notes() 报出（GroundingSearchDropNote）。groundingMetadata 常
	// 在多帧重复携带全量，按索引去重避免把同一候选的检索回执虚报成多路。
	droppedGroundingSearch map[int]bool
	// droppedGroundingRetrieval 记携带动态检索置信分（retrievalMetadata.
	// googleSearchDynamicRetrievalScore）的候选索引集合：IR 无槽位，与
	// droppedGroundingSearch 同款按候选索引跨帧去重计数经 Notes() 报出
	// （GroundingRetrievalDropNote）。与检索回执分账：二者可独立到达。
	droppedGroundingRetrieval map[int]bool
	// droppedGroundingSupportConfidence 记携带接地分段逐源置信分（groundingSupports[].
	// confidenceScores）的候选索引集合：IR 无槽位，与 droppedGroundingRetrieval
	// 同款按候选索引跨帧去重计数经 Notes() 报出（GroundingSupportConfidenceDropNote）。
	// 与动态检索置信分分账：那条是「是否触发搜索」，这条是「各来源对分段的支撑强度」。
	droppedGroundingSupportConfidence map[int]bool
	// droppedGroundingSupportRenderedParts 记携带接地分段渲染部件索引（groundingSupports[].
	// renderedParts）的候选索引集合：IR 无槽位，与 droppedGroundingSupportConfidence
	// 同款按候选索引跨帧去重计数经 Notes() 报出（GroundingSupportRenderedPartsDropNote）。
	// 与逐源置信分分账：那条是「各来源对分段的支撑强度」，这条是「分段关联了哪些渲染部件」。
	droppedGroundingSupportRenderedParts map[int]bool
	// droppedContinuationToken 记携带续跑令牌（continuationToken）的候选索引集合：
	// IR 无槽位，探测真载荷（非空串）后按候选索引跨帧去重计数经 Notes() 报出
	// （ContinuationTokenDropNote）。累计式上游每帧重发同一候选，按索引去重避免把
	// 同一候选的续跑令牌虚报成多路。与 FinishReasonNonSafetyNote 分账：那条报
	// CONTINUATION 枚举被折成非安全停因，这条报随附的续跑令牌载荷被丢。
	droppedContinuationToken map[int]bool
}

type openBlock struct {
	index int
	kind  ir.BlockType
}

func newStreamDecoder() *streamDecoder { return &streamDecoder{} }

// mergeGeminiUsageSnapshot 在未扣缓存的原始 usageMetadata 快照上按键存在覆盖：
// Gemini usageMetadata 是累计快照而非增量，显式 0（如全命中缓存后的新鲜输入、清零的
// thoughts）必须覆盖旧值，缺席键保留旧值；合并完成后统一 convertUsage 扣缓存。
func mergeGeminiUsageSnapshot(dst *wireUsage, cur wireUsage, rawData string) {
	var top map[string]json.RawMessage
	var um map[string]json.RawMessage
	if json.Unmarshal([]byte(rawData), &top) == nil && top != nil {
		if raw, ok := protoJSONRawKey(top, "usageMetadata", "usage_metadata"); ok {
			_ = json.Unmarshal(raw, &um)
		}
	}
	if um == nil {
		*dst = cur
		return
	}
	has := func(camel, snake string) bool {
		_, ok := protoJSONRawKey(um, camel, snake)
		return ok
	}
	if has("promptTokenCount", "prompt_token_count") {
		dst.PromptTokenCount = cur.PromptTokenCount
	}
	if has("candidatesTokenCount", "candidates_token_count") {
		dst.CandidatesTokenCount = cur.CandidatesTokenCount
	}
	if has("cachedContentTokenCount", "cached_content_token_count") {
		dst.CachedContentTokens = cur.CachedContentTokens
	}
	if has("thoughtsTokenCount", "thoughts_token_count") {
		dst.ThoughtsTokenCount = cur.ThoughtsTokenCount
	}
	if has("toolUsePromptTokenCount", "tool_use_prompt_token_count") {
		dst.ToolUsePromptTokenCount = cur.ToolUsePromptTokenCount
	}
	if has("totalTokenCount", "total_token_count") {
		dst.TotalTokenCount = cur.TotalTokenCount
	}
	if has("promptTokensDetails", "prompt_tokens_details") {
		dst.PromptTokensDetails = cur.PromptTokensDetails
	}
	if has("candidatesTokensDetails", "candidates_tokens_details") {
		dst.CandidatesTokensDetails = cur.CandidatesTokensDetails
	}
	if has("responseTokensDetails", "response_tokens_details") {
		dst.ResponseTokensDetails = cur.ResponseTokensDetails
	}
	if has("cacheTokensDetails", "cache_tokens_details") {
		dst.CacheTokensDetails = cur.CacheTokensDetails
	}
	if has("toolUsePromptTokensDetails", "tool_use_prompt_tokens_details") {
		dst.ToolUsePromptTokensDetails = cur.ToolUsePromptTokensDetails
	}
}

// Notes 实现 codec.StreamNotes。
//
// 多候选说明在这里生成而不在 Feed 里 append：数字要的是整流的结论。
func (d *streamDecoder) Notes() []string {
	notes := d.notes
	if len(d.droppedCandIdx) > 0 {
		notes = append(notes, codec.DroppedCandidatesNote(len(d.droppedCandIdx)))
	}
	if d.droppedBadFrames > 0 {
		notes = append(notes, codec.BadFrameSkipNote(d.droppedBadFrames))
		d.droppedBadFrames = 0
	}
	if d.cumulativeFrames > 0 {
		notes = append(notes, codec.CumulativeTextNote(d.cumulativeFrames))
		d.cumulativeFrames = 0
	}
	if d.rewoundFrames > 0 {
		notes = append(notes, codec.RewoundTextNote(d.rewoundFrames))
		d.rewoundFrames = 0
	}
	if d.nulParts > 0 {
		notes = append(notes, codec.NulTextStripNote(d.nulParts))
		d.nulParts = 0
	}
	if d.droppedUnknownParts > 0 {
		kinds := make([]string, 0, len(d.unknownPartKinds))
		for k := range d.unknownPartKinds {
			kinds = append(kinds, k)
		}
		sort.Strings(kinds)
		notes = append(notes, codec.DroppedUnknownPartsNote(kinds, d.droppedUnknownParts))
		d.droppedUnknownParts = 0
		d.unknownPartKinds = nil
	}
	if len(d.droppedPartAux) > 0 {
		kinds := make([]string, 0, len(d.partAuxKinds))
		for k := range d.partAuxKinds {
			kinds = append(kinds, k)
		}
		sort.Strings(kinds)
		notes = append(notes, codec.DroppedPartAuxiliaryKeysNote(kinds, len(d.droppedPartAux)))
		d.droppedPartAux = nil
		d.partAuxKinds = nil
	}
	if d.droppedCitations > 0 {
		notes = append(notes, codec.DroppedCitationsNote(d.droppedCitations))
		d.droppedCitations = 0
	}
	if d.droppedLogprobs > 0 {
		notes = append(notes, codec.LogProbsDropNote(d.droppedLogprobs))
		d.droppedLogprobs = 0
	}
	if d.droppedModalityDetails > 0 {
		notes = append(notes, codec.ModalityUsageDropNote(d.droppedModalityDetails))
		d.droppedModalityDetails = 0
	}
	if d.droppedSafetyRatings > 0 {
		notes = append(notes, codec.SafetyRatingsDropNote(d.droppedSafetyRatings))
		d.droppedSafetyRatings = 0
	}
	if d.droppedPromptSafetyRatings > 0 {
		notes = append(notes, codec.PromptSafetyRatingsDropNote(d.droppedPromptSafetyRatings))
		d.droppedPromptSafetyRatings = 0
	}
	if d.droppedCitationLicenses > 0 {
		notes = append(notes, codec.CitationLicenseDropNote(d.droppedCitationLicenses))
		d.droppedCitationLicenses = 0
	}
	if d.droppedCitationPublicationDates > 0 {
		notes = append(notes, codec.CitationPublicationDateDropNote(d.droppedCitationPublicationDates))
		d.droppedCitationPublicationDates = 0
	}
	if len(d.droppedGroundingSearch) > 0 {
		notes = append(notes, codec.GroundingSearchDropNote(len(d.droppedGroundingSearch)))
		d.droppedGroundingSearch = nil
	}
	if len(d.droppedGroundingRetrieval) > 0 {
		notes = append(notes, codec.GroundingRetrievalDropNote(len(d.droppedGroundingRetrieval)))
		d.droppedGroundingRetrieval = nil
	}
	if len(d.droppedGroundingSupportConfidence) > 0 {
		notes = append(notes, codec.GroundingSupportConfidenceDropNote(len(d.droppedGroundingSupportConfidence)))
		d.droppedGroundingSupportConfidence = nil
	}
	if len(d.droppedGroundingSupportRenderedParts) > 0 {
		notes = append(notes, codec.GroundingSupportRenderedPartsDropNote(len(d.droppedGroundingSupportRenderedParts)))
		d.droppedGroundingSupportRenderedParts = nil
	}
	if len(d.droppedContinuationToken) > 0 {
		notes = append(notes, codec.ContinuationTokenDropNote(len(d.droppedContinuationToken)))
		d.droppedContinuationToken = nil
	}
	return codec.DedupeNotes(notes)
}

func (d *streamDecoder) Feed(event, data string) ([]ir.Event, error) {
	if d.done || d.irHalted {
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

func (d *streamDecoder) feedOne(_, data string) ([]ir.Event, error) {
	data = strings.TrimSpace(data)
	if data == "" {
		return nil, nil
	}
	var frame wireResponse
	if err := json.Unmarshal([]byte(data), &frame); err != nil {
		if json.Valid([]byte(data)) {
			// 不动 code（wireError.UnmarshalJSON 自处理数字与字符串 code），只归一 message/status。
			if norm, ok := codec.NormalizeStreamErrorJSON([]byte(data), nil, []string{"message", "status"}, false); ok {
				var f2 wireResponse
				if json.Unmarshal(norm, &f2) == nil && f2.Error != nil && wireErrorPresent(f2.Error) {
					d.done = true
					return d.emitErrorOnce(codec.WithRetryAfter(convertError(0, f2.Error), nil)), nil
				}
			}
		}
		// 帧外层解不开：交 ClassifyBadFrame 按「有没有完整文档已解出来」分类——
		// 纯垃圾帧包裹 ErrSkipFrame（Feed 计数跳过续流），残缺多文档行返回内容
		// 损坏错误（fail-fast，除非 FeedWithSplit 能干净拆开）。
		return nil, codec.ClassifyBadFrame(err, data)
	}
	// 错误可能以流内帧的形式出现，而非 HTTP 状态码。
	if wireErrorPresent(frame.Error) {
		d.done = true
		return d.emitErrorOnce(codec.WithRetryAfter(convertError(0, frame.Error), nil)), nil
	}

	var out []ir.Event
	if frame.ResponseID != "" {
		d.messageID = frame.ResponseID
	}
	if frame.ModelVersion != "" {
		d.model = frame.ModelVersion
	}
	out = append(out, d.start(frame)...)

	if frame.UsageMetadata != nil {
		_, droppedModality := convertUsage(*frame.UsageMetadata)
		d.droppedModalityDetails += droppedModality
		mergeGeminiUsageSnapshot(&d.usageWire, *frame.UsageMetadata, data)
		merged, _ := convertUsage(d.usageWire)
		d.usage = &merged
		if t := usageTierEcho(*frame.UsageMetadata); t != "" {
			d.serviceTier = t
		}
	}
	// 整个请求被安全策略拒了（无候选输出）：从 promptFeedback 读出原因。
	// 若本帧或更早的帧已经给了候选 parts，blockReason 只作参考，不覆盖停因。
	if frame.PromptFeedback != nil {
		if br := frame.PromptFeedback.BlockReason; isPromptBlockReason(br) &&
			!d.sawCandidateOutput && !candidatesHaveParts(frame.Candidates) {
			d.stopReason = ir.StopContentFilter
			d.sawBusinessStop = true
			d.terminal.SawTerminalSignal = true
			d.terminal.StopReason = d.stopReason
			d.terminal.State = ir.TerminalStateForStopReason(d.stopReason)
			// 停因只说「被内容过滤挡了」，具体哪条策略命中在原文串里，带出。
			d.notes = append(d.notes, codec.BlockReasonNote(br))
		}
		// prompt 级按类别安全评级：与候选级同维、异源（评的是 prompt 本身），IR 无
		// 结构化槽位，累计计数经 Notes() 用 prompt 专属措辞报出。不以 blockReason 为
		// 前提——未拦截时的信息性评级同样被丢弃，与候选级 safetyRatings 同款处置。
		d.droppedPromptSafetyRatings += len(frame.PromptFeedback.SafetyRatings)
	}

	for _, cand := range frame.Candidates {
		// 只处理第一路：IR 是单条响应，其余候选无处安放。
		// 丢是结构决定的，但必须说出来——客户端为全部候选付了 token。
		// 按不同索引计路数（稀疏 index 不虚报），与 chat 流式同口径（r287tc）。
		if cand.Index != 0 {
			if d.droppedCandIdx == nil {
				d.droppedCandIdx = map[int]bool{}
			}
			d.droppedCandIdx[cand.Index] = true
			continue
		}
		if cand.FinishMessage != "" {
			d.notes = append(d.notes, codec.FinishDetailNote(cand.FinishMessage))
		}
		if cand.Content != nil {
			if len(cand.Content.Parts) > 0 {
				d.sawCandidateOutput = true
			}
			events, err := d.decodeParts(cand.Content.Parts)
			if err != nil {
				return nil, err
			}
			out = append(out, events...)
		}
		// 来源标注随候选到达（grounding 通常在收尾帧带一次）。挂到已开的文本块
		// 上：聚合器按 EvCitation 的 Index 找块累加，块即使已闭合也仍在表里。
		// 没有文本块可挂（纯函数调用候选）时计数经 Notes() 报出，不静默。
		if cits := candidateCitations(cand); len(cits) > 0 {
			if d.emittedCiteURLs == nil {
				d.emittedCiteURLs = map[string]bool{}
			}
			// Gemini 流式常在多帧（文本帧、grounding 更新帧、finishReason 收尾帧）
			// 重复携带全量 groundingMetadata；跨帧按 URL 去重已发来源，避免下游
			// Chat/Responses annotations 按递增 index 累出重复标注。
			fresh := make([]ir.Citation, 0, len(cits))
			for _, c := range cits {
				// 去重键是 (URL, CitedText)：同一来源可支撑多个不同片段，
				// 仅按 URL 去重会把后几段引用吞掉；而重复帧携带的同一来源
				// 同一片段仍按键去重（无 CitedText 时退化为按 URL 去重）。
				key := c.URL + "\x00" + c.CitedText
				if !d.emittedCiteURLs[key] {
					d.emittedCiteURLs[key] = true
					fresh = append(fresh, c)
				}
			}
			if len(fresh) > 0 {
				if d.sawText {
					out = append(out, ir.Event{Type: ir.EvCitation, Index: d.textIndex, Citations: fresh})
				} else {
					d.droppedCitations += len(fresh)
				}
			}
		}
		// 逐 token 对数概率：IR 没有槽位，探测真载荷后计数报出（与 chat/responses
		// 解码器同款载荷感知判据，见 hasGeminiLogProbsPayload）。空壳对象
		// （topCandidates/chosenCandidates 皆空）不算丢弃、不计数——朴素存在性判据
		// 会把它误报成 LogProbsDropNote（假阳性，违反规则 a）。
		// avgLogprobs 标量均值是同一维度的独立回执：只带均值（明细缺席/空壳）
		// 同样是真载荷，非 nil 即计（0 是合法均值），与明细同候选只计一次。
		if hasGeminiLogProbsPayload(cand.LogprobsResult) || cand.AvgLogprobs != nil {
			d.droppedLogprobs++
		}
		// 按类别内容安全评级：IR 无结构化槽位，探测计数报出（与 logprobsResult
		// 同款）。空数组/缺席 len 为 0，不误计。
		d.droppedSafetyRatings += len(cand.SafetyRatings)
		// 引用来源的 license：ir.Citation 无槽位，探测计数报出（CitationLicenseDropNote）。
		d.droppedCitationLicenses += countCitationLicenses(cand)
		// 引用来源的 publicationDate：与 license 同维，ir.Citation 无槽位，探测真载荷
		// 计数报出（CitationPublicationDateDropNote）。空壳 {} 不计。
		d.droppedCitationPublicationDates += countCitationPublicationDates(cand)
		// Google Search 检索回执（webSearchQueries/searchEntryPoint）：IR 无槽位，
		// 探测真载荷后按候选索引跨帧去重计数报出（GroundingSearchDropNote）。
		if groundingSearchPayload(cand.GroundingMetadata) {
			if d.droppedGroundingSearch == nil {
				d.droppedGroundingSearch = map[int]bool{}
			}
			d.droppedGroundingSearch[cand.Index] = true
		}
		// 动态检索置信分（retrievalMetadata.googleSearchDynamicRetrievalScore）：
		// IR 无槽位，探测真载荷后按候选索引跨帧去重计数报出（GroundingRetrievalDropNote）。
		if groundingRetrievalPayload(cand.GroundingMetadata) {
			if d.droppedGroundingRetrieval == nil {
				d.droppedGroundingRetrieval = map[int]bool{}
			}
			d.droppedGroundingRetrieval[cand.Index] = true
		}
		// 接地分段逐源置信分（groundingSupports[].confidenceScores）：IR 无槽位，
		// 探测真载荷后按候选索引跨帧去重计数报出（GroundingSupportConfidenceDropNote）。
		if groundingSupportConfidencePayload(cand.GroundingMetadata) {
			if d.droppedGroundingSupportConfidence == nil {
				d.droppedGroundingSupportConfidence = map[int]bool{}
			}
			d.droppedGroundingSupportConfidence[cand.Index] = true
		}
		// 接地分段渲染部件索引（groundingSupports[].renderedParts）：IR 无槽位，
		// 探测真载荷后按候选索引跨帧去重计数报出（GroundingSupportRenderedPartsDropNote）。
		if groundingSupportRenderedPartsPayload(cand.GroundingMetadata) {
			if d.droppedGroundingSupportRenderedParts == nil {
				d.droppedGroundingSupportRenderedParts = map[int]bool{}
			}
			d.droppedGroundingSupportRenderedParts[cand.Index] = true
		}
		// 续跑令牌（continuationToken）：IR 无槽位，探测真载荷（非空串）后按候选
		// 索引跨帧去重计数报出（ContinuationTokenDropNote）。空串/null 空壳不计
		// （规则 a）。不以 finishReason=CONTINUATION 为前提：流式中途检查点
		// finishReason 缺席时同样可携带令牌（is_resumable_finish_reason 含 None）。
		if cand.ContinuationToken != "" {
			if d.droppedContinuationToken == nil {
				d.droppedContinuationToken = map[int]bool{}
			}
			d.droppedContinuationToken[cand.Index] = true
		}
		if cand.FinishReason != "" {
			sr := convertFinishReason(cand.FinishReason)
			if isGeminiMalformedFinishReason(cand.FinishReason) {
				d.malformedReason = cand.FinishReason
				d.malformedFinishMsg = cand.FinishMessage
			} else {
				d.malformedReason = ""
				d.malformedFinishMsg = ""
			}
			if sr != "" {
				d.stopReason = sr
				d.sawBusinessStop = true
				d.terminal.SawTerminalSignal = true
				d.terminal.StopReason = sr
				d.terminal.State = ir.TerminalStateForStopReason(sr)
			}
			// 非安全拦截类原枚举（OTHER / LANGUAGE / 未识别新枚举 / 有工具块兜底
			// 的 MALFORMED_*）：原值回带报出，避免客户端误读成普通 end_turn。
			if finishReasonNeedsNonSafetyNote(cand.FinishReason) {
				d.notes = append(d.notes, codec.FinishReasonNonSafetyNote(cand.FinishReason))
			}
		}
	}
	return out, nil
}

func (d *streamDecoder) start(frame wireResponse) []ir.Event {
	if d.started {
		return nil
	}
	d.started = true
	return []ir.Event{{
		Type:      ir.EvMessageStart,
		MessageID: d.messageID,
		Model:     d.model,
	}}
}

func (d *streamDecoder) decodeParts(parts []wirePart) ([]ir.Event, error) {
	var out []ir.Event
	frameSigs := map[string]struct{}{}
	for partOrd, p := range parts {
		if p.FunctionCall == nil && len(d.partialStack) > 0 {
			out = append(out, d.closeAllPartialTools()...)
		}
		// 已知内容 part 上并列携带的未建模附属键（speechMetadata/partMetadata 等）：
		// 已知内容照常转发，附属键无 IR 槽位被静默丢弃。按 part 序号+键集跨帧去重
		// 计数（累计式上游每帧重发同一 part），经 Notes() 报出。与下方纯未知 part
		// 的 hasUnknownContent 计数分账（auxiliaryUnknownKeys 对纯未知/纯媒体返回 nil）。
		if aux := p.auxiliaryUnknownKeys(); len(aux) > 0 {
			key := fmt.Sprintf("%d:%s", partOrd, strings.Join(aux, ","))
			if !d.droppedPartAux[key] {
				if d.droppedPartAux == nil {
					d.droppedPartAux = map[string]bool{}
				}
				d.droppedPartAux[key] = true
				if d.partAuxKinds == nil {
					d.partAuxKinds = map[string]bool{}
				}
				for _, k := range aux {
					d.partAuxKinds[k] = true
				}
			}
		}
		switch {
		case p.FunctionCall != nil:
			// 经典整参函数调用一次发齐开/参/闭三事件；Vertex/Gemini progressive
			// 分片（partialArgs / willContinue）则按 jsonPath 增量组装到单个块里，
			// 无名空壳只负责收口、绝不生成幽灵工具。
			out = append(out, d.handleStreamFunctionCall(p, frameSigs)...)
			// functionCall 与媒体同体时本分支先命中，纯媒体分支不再执行：
			// 丢弃处置与 text 分支同款，必须报出 droppedResponseMediaNote，
			// 否则「画了被我们丢了」在工具调用路径上静默无声。
			if p.InlineData != nil || p.FileData != nil {
				d.notes = append(d.notes, droppedResponseMediaNote(p))
			}

		case p.Thought:
			// 进入新的思考段会关闭当前正文块，后续正文属于独立新段，
			// 不能继续拿上一段正文的前缀游标做累计/回退截断。
			d.emittedText.Reset()
			text := d.stripNul(p.Text)
			if d.current != nil && d.current.kind == ir.BlockThinking && d.curThoughtSigSeen &&
				(p.ThoughtSignature != "" || text != "") {
				out = append(out, d.closeCurrent()...)
			}
			out = append(out, d.switchTo(ir.BlockThinking)...)
			// 推理正文只做 NUL 清理，不做累计检测：thought 与正文是两条
			// 独立的文本流，共用一个前缀游标会让 thought 的重复前缀
			// 被误判成正文的回退。签名照常透传。
			if text != "" {
				out = append(out, ir.Event{Type: ir.EvThinkingDelta, Index: d.current.index, Text: text})
			}
			if p.ThoughtSignature != "" {
				out = append(out, ir.Event{
					Type:          ir.EvSigDelta,
					Index:         d.current.index,
					Text:          p.ThoughtSignature,
					SignatureFrom: Name,
				})
				d.curThoughtSigSeen = true
			}
			// thought 与媒体同体（图像生成模型的思考段可携带渲染预览）时
			// 本分支先命中：媒体照旧不转发，但必须与纯媒体 part 同款报出
			// droppedResponseMediaNote，处置与 text 分支一致。
			if p.InlineData != nil || p.FileData != nil {
				d.notes = append(d.notes, droppedResponseMediaNote(p))
			}

		case p.Text != "":
			// 先剥 NUL（清完为空则不发文增量），再按前缀比对
			// 把累计式上游重发的全文压成新增后缀。ok=false 表示这帧没有
			// 净增长（纯重复或回退），吞掉空增量但**不能**连带吞掉签名：
			// 上游常在收尾帧重发同一段文本、只新带 thoughtSignature。
			text := d.stripNul(p.Text)
			if text != "" {
				if delta, ok := d.classifyText(text); ok {
					out = append(out, d.switchTo(ir.BlockText)...)
					// 记下文本块索引：随后到达的来源标注（候选级 grounding/citation）
					// 要挂到这个块上。switchTo 后 d.current 必为文本块（本就开着或刚开）。
					d.textIndex = d.current.index
					d.sawText = true
					out = append(out, ir.Event{Type: ir.EvTextDelta, Index: d.current.index, Text: delta})
				}
			}
			if p.ThoughtSignature != "" {
				out = append(out, d.emitTextPartSig(p.ThoughtSignature)...)
			}
			// 同一 part 既带 text 又带媒体（inlineData/fileData）时，text 分支先
			// 命中，下面的纯媒体分支不再执行——媒体仍按「响应方向不转发」丢弃，但
			// 必须与纯媒体 part 同款报出 droppedResponseMediaNote。否则这次丢弃静默
			// 无声：客户端只看到文字，分不清「模型没画」与「画了被我们丢了」，而漏报
			// 与假阳性同样是缺口。图像生成模型（gemini-2.5-flash-image 等）的收尾
			// part 可能文图同体，正是这条路径。
			if p.InlineData != nil || p.FileData != nil {
				d.notes = append(d.notes, droppedResponseMediaNote(p))
			}

		case p.InlineData != nil || p.FileData != nil:
			// 模型返回的图片本服务不往下游转：IR 的图片块只用于请求方向，
			// 三个下游协议对响应内图片的表达各不相同且都不通用。
			//
			// 但要出说明：客户端只看到文字时分不出「模型没画」与
			// 「画了被我们丢了」，而这两者的下一步动作完全不同。
			d.notes = append(d.notes, droppedResponseMediaNote(p))

		case p.ThoughtSignature != "":
			// 无 text 的非 thought 纯签名 part（Gemini 收尾帧常见形态）。
			// 若同时携带 executableCode/toolCall 等未建模载荷（hasUnknownContent
			// 不排除 thoughtSignature），仍须计入 unmodeled 丢弃，不被签名分支掩盖。
			if p.hasUnknownContent() {
				d.droppedUnknownParts++
				if d.unknownPartKinds == nil {
					d.unknownPartKinds = map[string]bool{}
				}
				for _, k := range p.unknownKeys {
					d.unknownPartKinds[k] = true
				}
			}
			out = append(out, d.emitTextPartSig(p.ThoughtSignature)...)

		default:
			// 未建模的 part 种类（executableCode / codeExecutionResult /
			// videoMetadata / 未来新增）：wirePart 没有对应字段，此前落到
			// switch 外被静默跳过。计数并记种类名，经 Notes() 报出。
			if p.hasUnknownContent() {
				d.droppedUnknownParts++
				if d.unknownPartKinds == nil {
					d.unknownPartKinds = map[string]bool{}
				}
				for _, k := range p.unknownKeys {
					d.unknownPartKinds[k] = true
				}
			}
		}
	}
	return out, nil
}

// stripNul 剥掉正文里的 NUL 字节并计数。上游偶尔把 \u0000 交织进文本，
// 它会毒化下游终端与日志解析器。剥完为空表示这帧本就只含 NUL。
func (d *streamDecoder) stripNul(s string) string {
	clean := stripNulText(s)
	if clean != s {
		d.nulParts++
	}
	return clean
}

// stripNulText 是流式与非流式共用的 NUL 剥离：同一处措辞、同一处置，
// 免得一次丢弃在两条路径上说法不同。不含 NUL 时原样返回（不做分配）。
func stripNulText(s string) string {
	if !strings.ContainsRune(s, 0) {
		return s
	}
	return strings.ReplaceAll(s, "\x00", "")
}

// classifyText 把一帧正文压成相对已下发文本的净增量。
//
// 本协议「每帧一个完整响应对象」的模型下，有的上游按累计式发正文——
// 每帧携带从头到当前的全部文本，而不是增量。直接逐帧转发会让客户端看到
// 文本不断重复叠加。这里按前缀比对：
//   - text 以已下发文本为前缀：是累计帧，只放行新增后缀（delta 为空则吞掉）；
//   - 已下发文本以 text 为前缀：是重复或回退帧，增量流无法表达负增长，吞掉；
//   - 其余：当作正常增量帧原样放行。
//
// 已知取舍：真正的增量上游若恰好发来一整段与已下发文本前缀相同的帧，会被
// 误判为累计帧而只放行后缀。误判概率随文本长度指数下降，参考实现同此取舍
// （见 CumulativeTextNote 的 doc 注释）。
func (d *streamDecoder) classifyText(text string) (string, bool) {
	emitted := d.emittedText.String()
	switch {
	case emitted == text:
		// 纯重复帧：一字未增，吞掉。
		d.rewoundFrames++
		return "", false
	case emitted != "" && strings.HasPrefix(text, emitted):
		// 累计帧：带出了新增后缀，只放行后缀。
		d.cumulativeFrames++
		delta := text[len(emitted):]
		d.emittedText.WriteString(delta)
		return delta, delta != ""
	case emitted != "" && strings.HasPrefix(emitted, text):
		// 回退帧：比已下发的短且是其前缀，增量流表达不了负增长，吞掉。
		d.rewoundFrames++
		return "", false
	default:
		d.emittedText.WriteString(text)
		return text, true
	}
}

// droppedResponseMediaNote 是响应内媒体被丢弃的说明。
//
// 流式与非流式共用这一个出处：两处各写一份措辞的症状是同一次丢弃在
// 流式与探测路径上说法不同，而读说明的人会以为那是两件不同的事。
//
// 带上 media type：丢的是图还是音频决定客户端下一步怎么办，
// 只说「有个媒体块丢了」等于没说。
func droppedResponseMediaNote(p wirePart) string {
	media := "unknown"
	switch {
	case p.InlineData != nil && p.InlineData.MimeType != "":
		media = p.InlineData.MimeType
	case p.FileData != nil && p.FileData.MimeType != "":
		media = p.FileData.MimeType
	}
	return "dropped a " + media + " part from the response (" + Name +
		" is the only protocol expressing it and the neutral representation " +
		"carries media only in the request direction)"
}

// candidateCitations 从 gemini 候选的来源标注里抽出可移植的 URL 引用，按 URL
// 去重。citationMetadata.citationSources 与 groundingMetadata 的 web /
// retrievedContext 块都带 URI，合并成 ir.Citation——chat 的 annotations、
// anthropic 的 citations 填的是同一个槽位，gemini 上游此前整路静默丢弃。
//
// 只保全来源身份（URL+标题+被引原文），不携带数字范围：gemini 的
// startIndex/endIndex 是相对所属 Part 的**字节**偏移（官方 Segment 文档），而 ir.Citation.Start/End
// 是单个文本块内的 **rune** 偏移，且流式正文按累计/回退帧下发（见
// classifyText），字节→rune 换算在这条路径上不可靠——错位的引用会把来源挂到
// 错误的文字段上，比不带范围更糟。范围缺席时 HasRange 为假，下游编码器照常
// 按「只有 URL 的引用」处置，Portable 仍为真，来源身份不丢。
func candidateCitations(c wireCandidate) []ir.Citation {
	cits, _ := candidateCitationsWithParts(c)
	return cits
}

// candidateCitationsWithParts 与 candidateCitations 同批引用，额外返回平行
// 的 partHints：由 groundingSupports.segment.partIndex 指出的原 Part 下标，
// 非 grounding 片段或上游未给 partIndex 时为 -1。非流式据此把引用挂到对应
// Part 产出的文本块，而不是把所有来源都堆到第一个文本块上。
func candidateCitationsWithParts(c wireCandidate) ([]ir.Citation, []int) {
	var out []ir.Citation
	var hints []int
	seenURL := map[string]bool{}
	bareIdx := map[string]int{} // 仅当该 URL 仍是一条无 CitedText 的裸条目时 >=0
	seenSeg := map[string]bool{}
	add := func(url, title, cited string, partHint int) {
		if url == "" {
			return
		}
		if cited == "" {
			if seenURL[url] {
				return
			}
			seenURL[url] = true
			bareIdx[url] = len(out)
			out = append(out, ir.Citation{URL: url, Title: title})
			hints = append(hints, -1)
			return
		}
		segKey := url + "\x00" + cited
		if seenSeg[segKey] {
			return
		}
		seenSeg[segKey] = true
		seenURL[url] = true
		// 同 URL 若已有裸来源（如 citationSources 只给了 URI），首段引用
		// 升级该条目补齐 CitedText，避免同一 URL 同时出现裸条与片段条；
		// 后续不同片段另起条目，官方支持同一 URL 多处高亮（Bifrost 同此）。
		if bi, ok := bareIdx[url]; ok && bi >= 0 {
			out[bi].CitedText = cited
			bareIdx[url] = -1
			if partHint >= 0 {
				hints[bi] = partHint
			}
			return
		}
		out = append(out, ir.Citation{URL: url, Title: title, CitedText: cited})
		hints = append(hints, partHint)
	}
	if c.CitationMetadata != nil {
		for _, s := range c.CitationMetadata.CitationSources {
			add(s.URI, s.Title, "", -1)
		}
	}
	if gm := c.GroundingMetadata; gm != nil {
		if len(gm.GroundingSupports) > 0 {
			// 官方 GroundingSupport 是「一段文字 -> 多个来源」：按
			// (support, chunkIdx) 逐对产出引用（对齐 Bifrost），多源片段
			// 与同 URL 多段被引都不能按 chunk/URL 折叠掉。
			for _, s := range gm.GroundingSupports {
				cited := ""
				partHint := -1
				if s.Segment != nil {
					cited = s.Segment.Text
					if s.Segment.PartIndex != nil {
						partHint = *s.Segment.PartIndex
					}
				}
				for _, idx := range s.GroundingChunkIndices {
					if idx < 0 || idx >= len(gm.GroundingChunks) {
						continue
					}
					ch := gm.GroundingChunks[idx]
					if ch.Web != nil && ch.Web.URI != "" {
						add(ch.Web.URI, ch.Web.Title, cited, partHint)
					}
					if ch.Maps != nil && ch.Maps.URI != "" {
						add(ch.Maps.URI, ch.Maps.Title, cited, partHint)
					}
				}
			}
			for _, ch := range gm.GroundingChunks {
				if ch.RetrievedContext != nil {
					add(ch.RetrievedContext.URI, ch.RetrievedContext.Title, ch.RetrievedContext.Text, -1)
				}
			}
		} else {
			for _, ch := range gm.GroundingChunks {
				if ch.Web != nil {
					add(ch.Web.URI, ch.Web.Title, "", -1)
				}
				if ch.Maps != nil {
					add(ch.Maps.URI, ch.Maps.Title, "", -1)
				}
				if ch.RetrievedContext != nil {
					add(ch.RetrievedContext.URI, ch.RetrievedContext.Title, ch.RetrievedContext.Text, -1)
				}
			}
		}
	}
	// url_context 工具的检索确认：只有 SUCCESS（或 UNSPECIFIED/空，即上游
	// 没给状态时默认成功）的 URL 才是模型实际用到的来源，映进 Citation；
	// ERROR/PAYWALL/UNSAFE 的 URL 模型没读到内容，不算引用、不采集。
	// 官方 proto 枚举 UrlRetrievalStatus 的值名**全部**带 URL_RETRIEVAL_STATUS_
	// 前缀（proto3 JSON 按枚举值名序列化，REST wire 即前缀形；google-genai
	// types.py 的 UrlRetrievalStatus 也只认前缀形，裸形 SUCCESS 反被判非法）。
	// 剥前缀归一后匹配：规范前缀形与历史裸形加性双形同判，成功/失败语义不变。
	if c.UrlContextMetadata != nil {
		for _, um := range c.UrlContextMetadata.UrlMetadata {
			status := strings.TrimPrefix(um.UrlRetrievalStatus, "URL_RETRIEVAL_STATUS_")
			switch status {
			case "", "UNSPECIFIED", "SUCCESS":
				add(um.RetrievedUrl, "", "", -1)
			}
		}
	}
	return out, hints
}

// countCitationLicenses 数候选的引用来源里携带非空 license 的条数。官方
// CitationSource.license 无 ir.Citation 槽位，candidateCitations 只映 URI，故这里
// 单独探测计数、经 CitationLicenseDropNote 报出。groundingChunks/urlContext 无 license
// 维，只看 citationMetadata.citationSources。流式与非流式共用同一判据（规则 b）。
func countCitationLicenses(c wireCandidate) int {
	var n int
	if c.CitationMetadata != nil {
		for _, s := range c.CitationMetadata.CitationSources {
			if s.License != "" {
				n++
			}
		}
	}
	return n
}

// countCitationPublicationDates 数候选的引用来源里携带非空 publicationDate 的条数。
// 官方 CitationSource.publicationDate（GoogleTypeDate {year,month,day}）无 ir.Citation
// 槽位，candidateCitations 只映 URI，故这里单独探测计数、经 CitationPublicationDateDropNote
// 报出。与 license 同维异形：publicationDate 是对象，空壳 {}（分量全零）不算载荷，
// 任一分量非零（含 year-only 部分日期）即真载荷（规则 a，与 groundingSearchPayload
// 空壳不计数同规）。只看 citationMetadata.citationSources，流式与非流式共用同一判据（规则 b）。
func countCitationPublicationDates(c wireCandidate) int {
	var n int
	if c.CitationMetadata != nil {
		for _, s := range c.CitationMetadata.CitationSources {
			if pd := s.PublicationDate; pd != nil && (pd.Year != 0 || pd.Month != 0 || pd.Day != 0) {
				n++
			}
		}
	}
	return n
}

// groundingSearchPayload 判定候选的 groundingMetadata 是否真的带了 Google Search
// 检索回执（webSearchQueries 非空查询串 / searchEntryPoint 非空 renderedContent
// 或 sdkBlob）。空壳（查询数组空、searchEntryPoint 为 {}）不算载荷、不计数，避免
// 朴素存在性判据的假阳性（与 hasGeminiLogProbsPayload 空壳不计数同规，规则 a）。
// 流式与非流式共用同一判据（规则 b）。
func groundingSearchPayload(gm *wireGroundingMetadata) bool {
	if gm == nil {
		return false
	}
	for _, q := range gm.WebSearchQueries {
		if strings.TrimSpace(q) != "" {
			return true
		}
	}
	if sep := gm.SearchEntryPoint; sep != nil {
		if sep.RenderedContent != "" || sep.SdkBlob != "" {
			return true
		}
	}
	return false
}

// groundingRetrievalPayload 判定候选的 groundingMetadata 是否真的带了动态检索置信分
// （retrievalMetadata.googleSearchDynamicRetrievalScore 非 nil）。空壳（retrievalMetadata
// 为 {}、分值缺席）不算载荷、不计数，避免朴素存在性判据的假阳性（与
// groundingSearchPayload 空壳不计数同规，规则 a）。0 是合法分值（「搜索无帮助」），
// 指针非 nil 即真载荷。流式与非流式共用同一判据（规则 b）。
func groundingRetrievalPayload(gm *wireGroundingMetadata) bool {
	if gm == nil || gm.RetrievalMetadata == nil {
		return false
	}
	return gm.RetrievalMetadata.GoogleSearchDynamicRetrievalScore != nil
}

// groundingSupportConfidencePayload 判定候选的 groundingMetadata 是否真的带了接地分段
// 逐源置信分（任一 groundingSupports[].confidenceScores 非空）。空壳（supports 为 []、
// confidenceScores 缺席/[]/null）不算载荷、不计数，避免朴素存在性判据的假阳性（与
// groundingRetrievalPayload 空壳不计数同规，规则 a）。0 是合法置信分（「完全不置信」），
// 非空数组即真载荷。流式与非流式共用同一判据（规则 b）。
func groundingSupportConfidencePayload(gm *wireGroundingMetadata) bool {
	if gm == nil {
		return false
	}
	for _, s := range gm.GroundingSupports {
		if len(s.ConfidenceScores) > 0 {
			return true
		}
	}
	return false
}

// groundingSupportRenderedPartsPayload 判定候选的 groundingMetadata 是否真的带了接地分段
// 渲染部件索引（任一 groundingSupports[].renderedParts 非空）。空壳（supports 为 []、
// renderedParts 缺席/[]/null）不算载荷、不计数，避免朴素存在性判据的假阳性（与
// groundingSupportConfidencePayload 空壳不计数同规，规则 a）。索引 0 是合法值，
// 非空数组即真载荷。流式与非流式共用同一判据（规则 b）。
func groundingSupportRenderedPartsPayload(gm *wireGroundingMetadata) bool {
	if gm == nil {
		return false
	}
	for _, s := range gm.GroundingSupports {
		if len(s.RenderedParts) > 0 {
			return true
		}
	}
	return false
}

// hasGeminiLogProbsPayload 判定候选的 logprobsResult 是否真的带了逐 token 概率载荷。
//
// 官方 Candidate.logprobsResult 是一个**对象**（不同于 responses 把 output_text.logprobs
// 建模成顶层数组）：真载荷落在数组子字段 topCandidates / chosenCandidates 上，外加一个
// 标量摘要 logProbabilitySum。空壳形如 `{}` 或 `{"topCandidates":[],"chosenCandidates":[]}`
// ——字段在、数组空，意味着「上游根本没给概率」。
//
// 此前的判据是朴素的 `len(raw)>0 && string(raw)!="null"`，它把上述空壳对象也算一次丢弃，
// 于是每个带空 logprobsResult 的候选都会误报 LogProbsDropNote——违反「注记当且仅当真实
// 丢弃」这条不变量（误报与漏报同样是缺口，规则 a）。这与同族的 responses
// （hasLogProbsPayload，防空数组）、chat_completions（hasChatLogProbsPayload，轮次68 修）
// 早已是载荷感知形成**跨族不对称**：gemini 是最后一个仍用朴素存在性判据的族。
//
// 只有解析出至少一个数组元素（或一个显式的 logProbabilitySum 标量，说明上游确实算了概率）
// 才算真载荷；无法解析成对象时（异形/损坏）按「存在」保守计数，交由内容解码路径负责报错，
// 真实丢弃宁可报、不可漏。字符串比较只用来剔掉 null 字面量，不用来判空——避免对 `{ }`
// 这类带空白的合法空对象漏判。流式（decode_stream.go 候选循环）与非流式
// （DecodeResponseLossy）两条路径共用本函数，保证同损同判（规则 b）。
func hasGeminiLogProbsPayload(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	if s := strings.TrimSpace(string(raw)); s == "" || s == "null" {
		return false
	}
	var obj struct {
		TopCandidates     []json.RawMessage `json:"topCandidates"`
		ChosenCandidates  []json.RawMessage `json:"chosenCandidates"`
		LogProbabilitySum *float64          `json:"logProbabilitySum"`
		// protojson 蛇形内层别名（google-genai types.py LogprobsResult 的字段名
		// chosen_candidates/top_candidates/log_probability_sum；SDK convert_to_dict
		// 递归漏传 convert_keys 产出的「顶层 camel、内层 snake」混合 wire 形态即属
		// 此类）。与外层 logprobs_result 别名同款 camel 优先、snake 兜底：只认
		// camelCase 会把内层蛇形的真载荷判成空壳→静默丢弃无注记。
		TopCandidatesSnake     []json.RawMessage `json:"top_candidates"`
		ChosenCandidatesSnake  []json.RawMessage `json:"chosen_candidates"`
		LogProbabilitySumSnake *float64          `json:"log_probability_sum"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return true // 异形/损坏：保守按存在计，宁报勿漏。
	}
	return len(obj.TopCandidates) > 0 || len(obj.ChosenCandidates) > 0 || obj.LogProbabilitySum != nil ||
		len(obj.TopCandidatesSnake) > 0 || len(obj.ChosenCandidatesSnake) > 0 || obj.LogProbabilitySumSnake != nil
}

// emitTextPartSig 把非思考 part 上的 thoughtSignature 落成一个独立的仅签名
// 思考块（紧随文本块之后）：聚合器只把 EvSigDelta 收进 BlockThinking，若直接
// 往开着的文本块发签名事件会被静默丢弃。出站 Gemini 编码时若紧邻文本块会再并回。
func (d *streamDecoder) emitTextPartSig(sig string) []ir.Event {
	out := d.switchTo(ir.BlockThinking)
	// 签名块必须闭合后才能进入后续独立块，或复用给紧邻下一个纯签名事件；
	// 这里主动关块，避免后续普通 thought 文本被拼进无正文签名块混淆语义。
	out = append(out,
		ir.Event{Type: ir.EvSigDelta, Index: d.current.index, Text: sig, SignatureFrom: Name},
		ir.Event{Type: ir.EvBlockStop, Index: d.current.index},
	)
	d.current = nil
	return out
}

// switchTo 保证当前开着的块是指定种类：种类变了就先闭合旧块再开新块。
// 本协议的 parts 没有索引，块边界只能这样推出来。
func (d *streamDecoder) switchTo(kind ir.BlockType) []ir.Event {
	if d.current != nil && d.current.kind == kind {
		return nil
	}
	var out []ir.Event
	out = append(out, d.closeCurrent()...)

	index := d.nextIndex
	d.nextIndex++
	d.current = &openBlock{index: index, kind: kind}
	d.curThoughtSigSeen = false

	block := ir.Block{Type: kind}
	if kind == ir.BlockThinking {
		block.Thinking = &ir.Thinking{SignatureFrom: Name}
	}
	return append(out, ir.Event{Type: ir.EvBlockStart, Index: index, Block: &block})
}

func (d *streamDecoder) closeCurrent() []ir.Event {
	if d.current == nil {
		return nil
	}
	index := d.current.index
	d.current = nil
	d.curThoughtSigSeen = false
	return []ir.Event{{Type: ir.EvBlockStop, Index: index}}
}

// emitCall 把一个完整的函数调用发成开块、入参、闭块三个事件。
func (d *streamDecoder) emitCall(call *wireFunctionCall, signature string) ([]ir.Event, error) {
	// 工具块打断正文流：下一段正文从新块起算，前缀游标随块重置。
	d.emittedText.Reset()
	out := d.closeCurrent()
	if call != nil && call.Name != "" && (len(call.Args) == 0 || json.Valid(call.Args)) {
		d.sawUsableTool = true
	}

	index := d.nextIndex
	d.nextIndex++
	// 参数原样进 IR：残缺/非对象也不清空——{} 会让这次调用看起来是
	// 一次合法的无参调用，截断被无声吞掉。IR 槽位是字符串形态装得下
	// 原文，聚合器的 IncompleteTools 会把残缺值判出来，出站编码时
	// 再按目标协议的槽位形态处置（对象槽位挪 ir.RawArgsKey）。
	args := string(call.Args)
	if args == "null" {
		// 与下方 hasArgs 判据一致：args:null 视同无参（不是字面 "null" 参数），
		// 由出站编码器补 {} / "{}"。
		args = ""
	}
	use := &ir.ToolUse{ID: d.callID(call), Name: call.Name}
	if signature != "" {
		use.Signature = signature
		use.SignatureFrom = Name
	}
	out = append(out, ir.Event{Type: ir.EvBlockStart, Index: index, Block: &ir.Block{
		Type:    ir.BlockToolUse,
		ToolUse: use,
	}})
	// R9-11 省略 args 的无参调用不发空入参事件，由出站编码器统一补 "{}"/{}。
	if args != "" {
		out = append(out, ir.Event{Type: ir.EvToolInput, Index: index, Text: args})
	}
	out = append(out, ir.Event{Type: ir.EvBlockStop, Index: index})
	return out, nil
}

// handleStreamFunctionCall 区分经典整参调用与 progressive 流式分片。
//
// 判据与 Vercel google-language-model.ts 对齐：
//   - isStreamingChunk: partialArgs != nil，或 name 非空且外层 willContinue == true；
//   - isTerminalChunk: name 空、无 args、无 partialArgs 且 willContinue 未给出
//     （无名空壳只关当前开着的渐进工具，没开就什么都不产出）；
//   - 其余（含仅 {name} 无参完整调用）走原 emitCall。
//
// 组装本身不报损（正常能力转换）；只有无处安放的孤儿 partialArgs 续片丢弃时
// 才记 dropped 有损说明，且绝不给孤儿续片伪造 {} 块。
func (d *streamDecoder) handleStreamFunctionCall(p wirePart, frameSigs map[string]struct{}) []ir.Event {
	call := p.FunctionCall
	willContinue := call.WillContinue != nil && *call.WillContinue
	hasPartial := call.PartialArgs != nil
	hasArgs := len(call.Args) > 0 && string(call.Args) != "null"
	isStreamingChunk := hasPartial || (call.Name != "" && willContinue)
	isTerminalChunk := call.Name == "" && !hasArgs && !hasPartial && (call.WillContinue == nil || !willContinue)

	switch {
	case isStreamingChunk && call.Name != "":
		// 签名从 part 上取而不是从 thought part 上取（同 emitCall）。
		d.emittedText.Reset()
		out := d.closeCurrent()
		// 同 id 槽位已在打开（上游在分片上重复携带 name+id）：归入原块续写，
		// 不重复开块，也不打断其他并行打开的渐进工具。
		if call.ID != "" {
			if pos := d.findPartialSlotByID(call.ID); pos >= 0 {
				slot := d.partialStack[pos]
				if hasPartial {
					if delta := slot.acc.processPartialArgs(call.PartialArgs); delta != "" {
						out = append(out, ir.Event{Type: ir.EvToolInput, Index: slot.blockIndex, Text: delta})
					}
					if !willContinue && allPartialArgsDone(call.PartialArgs) {
						out = append(out, d.closePartialSlot(pos)...)
					}
				}
				return out
			}
		}

		index := d.nextIndex
		d.nextIndex++
		use := &ir.ToolUse{ID: d.callID(call), Name: call.Name}
		if p.ThoughtSignature != "" {
			use.Signature = p.ThoughtSignature
			use.SignatureFrom = Name
		}
		d.sawUsableTool = true
		out = append(out, ir.Event{Type: ir.EvBlockStart, Index: index, Block: &ir.Block{
			Type:    ir.BlockToolUse,
			ToolUse: use,
		}})

		// 新命名渐进调用不再强制 closeAllPartialTools：并行 progressive 工具允许
		// 交错下发 partialArgs，各自槽位按 id 或无名栈顶续写直至各自完成。
		slot := &partialToolSlot{
			blockIndex: index,
			name:       call.Name,
			wireID:     call.ID,
			blockID:    use.ID,
			acc:        newGeminiJSONAccumulator(),
		}
		d.partialStack = append(d.partialStack, slot)
		if hasPartial {
			if delta := slot.acc.processPartialArgs(call.PartialArgs); delta != "" {
				out = append(out, ir.Event{Type: ir.EvToolInput, Index: index, Text: delta})
			}
			if !willContinue && allPartialArgsDone(call.PartialArgs) {
				out = append(out, d.closePartialSlot(len(d.partialStack)-1)...)
			}
		}
		return out

	case isStreamingChunk:
		// 无名 partialArgs 续片：带 id 时优先路由到对应槽位，否则喂给栈顶
		// 当前打开的渐进工具槽位；无槽位则是孤儿分片。
		if len(d.partialStack) == 0 {
			d.notes = append(d.notes, noteGeminiOrphanPartialArgs)
			return nil
		}
		pos := len(d.partialStack) - 1
		if call.ID != "" {
			if matched := d.findPartialSlotByID(call.ID); matched >= 0 {
				pos = matched
			}
		}
		slot := d.partialStack[pos]
		var out []ir.Event
		if delta := slot.acc.processPartialArgs(call.PartialArgs); delta != "" {
			out = append(out, ir.Event{Type: ir.EvToolInput, Index: slot.blockIndex, Text: delta})
		}
		if !willContinue && allPartialArgsDone(call.PartialArgs) {
			out = append(out, d.closePartialSlot(pos)...)
		}
		return out

	case isTerminalChunk:
		if len(d.partialStack) == 0 {
			return nil
		}
		// 无名终止空壳按栈语义只 pop 栈顶（对齐 Vercel
		// finishActiveStreamingToolCall），带 id 时只收口对应槽位。
		if call.ID != "" {
			if pos := d.findPartialSlotByID(call.ID); pos >= 0 {
				return d.closePartialSlot(pos)
			}
		}
		return d.closePartialSlot(len(d.partialStack) - 1)

	default:
		// Gemini alt=sse 累计 parts 快照或代理重发会跨帧重复携带同一非空 functionCall.id。
		// 跨帧同 (id,name,args) 重发才是快照重发；同帧内两个 part 是并行调用、名字或入参
		// 不同的同 id 调用也是不同调用，一律保留并由 callID 分配不冲突的工具 id（对齐 Bifrost
		// streamCallID / callIDTaken：不丢调用，只为冲突分配新 id）。
		if call.ID != "" {
			if d.seenCallIDs == nil {
				d.seenCallIDs = map[string]struct{}{}
			}
			sig := canonicalGeminiCallSig(call)
			_, crossSeen := d.seenCallIDs[sig]
			_, inFrame := frameSigs[sig]
			if crossSeen && !inFrame {
				return nil
			}
			d.seenCallIDs[sig] = struct{}{}
			frameSigs[sig] = struct{}{}
		}
		// 经典完整调用若跟在尚未收尾的渐进调用后，先把渐进块闭合再发完整块。
		out := d.closeAllPartialTools()
		events, err := d.emitCall(call, p.ThoughtSignature)
		if err != nil {
			return out
		}
		return append(out, events...)
	}
}

// findPartialSlotByID 从栈顶向下按上游 functionCall.id 或 IR 工具块 ID
// 查找仍在打开的渐进槽位；未命中返回 -1。
func (d *streamDecoder) findPartialSlotByID(id string) int {
	for i := len(d.partialStack) - 1; i >= 0; i-- {
		s := d.partialStack[i]
		if s.wireID == id || s.blockID == id {
			return i
		}
	}
	return -1
}

func (d *streamDecoder) closePartialSlot(pos int) []ir.Event {
	slot := d.partialStack[pos]
	d.partialStack = append(d.partialStack[:pos], d.partialStack[pos+1:]...)
	var out []ir.Event
	if delta := slot.acc.closingDelta(); delta != "" {
		out = append(out, ir.Event{Type: ir.EvToolInput, Index: slot.blockIndex, Text: delta})
	}
	return append(out, ir.Event{Type: ir.EvBlockStop, Index: slot.blockIndex})
}

func (d *streamDecoder) closeAllPartialTools() []ir.Event {
	var out []ir.Event
	for len(d.partialStack) > 0 {
		out = append(out, d.closePartialSlot(len(d.partialStack)-1)...)
	}
	return out
}

// callID 取上游给的 id，没有就合成一个。
//
// 本协议的 functionCall 通常只有 name，而另外三个协议都要求调用 id
// 才能把结果回指到调用。合成的 id 会随响应发给客户端，客户端下一轮带回来，
// 编码请求时再由 id→name 表翻回名字。
func (d *streamDecoder) callID(call *wireFunctionCall) string {
	if d.usedToolIDs == nil {
		d.usedToolIDs = map[string]struct{}{}
	}
	if call.ID != "" {
		id := uniqueGeminiToolID(call.ID, d.usedToolIDs)
		d.usedToolIDs[id] = struct{}{}
		return id
	}
	for {
		d.callCounter++
		id := codec.SynthToolID(d.messageID, call.Name, d.callCounter)
		if _, taken := d.usedToolIDs[id]; !taken {
			d.usedToolIDs[id] = struct{}{}
			return id
		}
	}
}

func canonicalGeminiCallSig(call *wireFunctionCall) string {
	args := strings.TrimSpace(string(call.Args))
	if args == "null" {
		args = ""
	}
	if args != "" {
		var v any
		if err := json.Unmarshal([]byte(args), &v); err == nil {
			if b, err := json.Marshal(v); err == nil {
				args = string(b)
			}
		}
	}
	return call.ID + "\x00" + call.Name + "\x00" + args
}

// uniqueGeminiToolID 保留首次出现的上游 id；同 id 的不同调用追加 _2/_3 后缀避开冲突。
func uniqueGeminiToolID(base string, used map[string]struct{}) string {
	if _, taken := used[base]; !taken {
		return base
	}
	prefix := base
	if len(prefix) > 56 {
		prefix = prefix[:56]
	}
	for n := 2; ; n++ {
		id := fmt.Sprintf("%s_%d", prefix, n)
		if _, taken := used[id]; !taken {
			return id
		}
	}
}

// Finish 补终止事件。Gemini 无独立 message_stop，但必须以非空 finishReason
// 为业务终止前提；无 finishReason 的 EOF 判 PrematureEOF 发一次 EvError，
// 绝不把半截工具参数伪装成 StopToolUse/StopEndTurn。
func (d *streamDecoder) Finish() []ir.Event {
	if d.done || d.irHalted {
		return nil
	}
	d.done = true
	if !d.sawBusinessStop && d.stopReason == "" {
		d.terminal.State = ir.TerminalPrematureEOF
		return d.emitErrorOnce(codec.PrematureEOFError())
	}
	// MALFORMED_* 且没有可用工具块：半段文本/空回合不能按 end_turn 成功收尾，
	// 发一次可重试 ErrUpstream（502），让客户端/重试器走重试而非继续执行半截回答。
	if d.malformedReason != "" && !d.sawUsableTool {
		out := d.closeAllPartialTools()
		out = append(out, d.closeCurrent()...)
		d.terminal.SawTerminalSignal = false
		d.terminal.StopReason = ""
		d.terminal.State = ir.TerminalFailed
		return append(out, d.emitErrorOnce(malformedFinishError(d.malformedReason, d.malformedFinishMsg))...)
	}
	out := d.closeAllPartialTools()
	out = append(out, d.closeCurrent()...)
	delta := ir.Event{Type: ir.EvMessageDelta, StopReason: d.stopReason, Usage: d.usage, ServiceTier: d.serviceTier,
		MessageID: d.messageID, Model: d.model}
	if delta.StopReason == "" {
		delta.StopReason = ir.StopEndTurn
	}
	// R8-12 与聚合器/非流式同契约：仅干净结束 + 完整可用工具块升 tool_use，
	// MAX_TOKENS 等截断或错误停因不升；在 Finish 统一结算（与 functionCall 到达先后无关）。
	if d.sawUsableTool && (delta.StopReason == ir.StopEndTurn || delta.StopReason == "") {
		delta.StopReason = ir.StopToolUse
	}
	d.terminal.SawTerminalSignal = true
	d.terminal.StopReason = delta.StopReason
	d.terminal.State = ir.TerminalStateForStopReason(delta.StopReason)
	d.terminal.Usage = d.usage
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

// DecodeResponse 解非流式响应。数据面对上游一律流式，
// 这条路径只在 count_tokens 之类的接口用到。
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
	// 错误可能以 200 的 in-band {"error":{...}} 形式到达，而非 HTTP 状态码：
	// 此时 candidates 往往为空，照解下去会产出一份零内容的伪造「成功」，调用方
	// 据此记账并报告正常结束，上游的错误信息整段静默蒸发。流式路径对同一
	// wireResponse 类型已有此守卫（feedOne 的 frame.Error 分支），chat / responses
	// 的非流式解码同样有此守卫——gemini 非流式此前独缺，按规则 b（流式/非流式
	// 同损同报）与规则 c（请求/响应、跨族同类同报）补齐。归类与流式严格同源
	// convertError(0, w.Error)：不能传 w.Error.Code 当 HTTP status——google.rpc.Status.code
	// 在 0–16 是 gRPC 规范码（如 8=RESOURCE_EXHAUSTED、16=UNAUTHENTICATED），非 0 值会
	// 短路 convertError 的 status==0 分支并被 KindForStatus 误归 ErrInvalidRequest；
	// status==0 时函数内部自行采纳 e.Code>=100 的合法 HTTP 状态码并优先按 e.Status 归类。
	if wireErrorPresent(w.Error) {
		return nil, nil, convertError(0, w.Error)
	}
	var notes []string
	// 选定承载候选：优先 index 0，上游没给 0（如只回 2、5）时退到最小的
	// 「带 content」候选，而不是把整份回答丢成空白。丢掉的候选按不同索引计
	// 路数，不按最大 index 虚报。与 chat 非流式解码同口径（r287tc）；index 0
	// 在场时行为不变（含安全拦截的无正文候选仍由它承载 finishReason）。
	// r377oc：缺 0 回退不能只看 index 大小——最小 index 候选可能只有
	// finishReason 没有 content（如 SAFETY/RECITATION 拦截路），此时正文在
	// 更高 index 的带 content 候选上，按最小 index 选会把整份回答塌成空白。
	// chat 的回退只认 Message != nil 的路，这里镜像为 Content != nil；
	// 全部候选都无 content 时才退回最小 index 承载停因。丢弃计数同口径：
	// 只有带 content 的非承载候选才算「丢了一路回答」，finish-only 候选
	// 不承载正文，不计入（chat 同样只计 Message != nil 的路）。
	targetIdx := 0
	hasZero := false
	lowestIdx := -1
	lowestContentIdx := -1
	for _, cand := range w.Candidates {
		if cand.Index == 0 {
			hasZero = true
		}
		if lowestIdx == -1 || cand.Index < lowestIdx {
			lowestIdx = cand.Index
		}
		if cand.Content != nil && (lowestContentIdx == -1 || cand.Index < lowestContentIdx) {
			lowestContentIdx = cand.Index
		}
	}
	if !hasZero {
		if lowestContentIdx >= 0 {
			targetIdx = lowestContentIdx
		} else if lowestIdx >= 0 {
			targetIdx = lowestIdx
		}
	}
	droppedIdx := map[int]bool{}
	nulParts := 0
	unknownParts := 0
	unknownKinds := map[string]bool{}
	// 已知内容 part 上并列携带的未建模附属键：与流式同判据（auxiliaryUnknownKeys），
	// 非流式单响应内各 part 互异，按 part 计一次（规则 b）。
	partAux := 0
	partAuxKinds := map[string]bool{}
	out := &ir.Response{ID: w.ResponseID, Model: w.ModelVersion, Content: []ir.Block{}}
	if w.UsageMetadata != nil {
		var droppedModality int
		out.Usage, droppedModality = convertUsage(*w.UsageMetadata)
		if droppedModality > 0 {
			notes = append(notes, codec.ModalityUsageDropNote(droppedModality))
		}
		// 档位回声随 usageMetadata 到达：此前不读→gemini 上游的实际执行档位
		// 静默丢失、客户端看不到也无注记。归一后原值进 IR，跨族由入站编码器
		// 的 MapServiceTierEcho/TierEchoDropNote 处理。
		out.ServiceTier = usageTierEcho(*w.UsageMetadata)
	}
	if w.PromptFeedback != nil {
		if br := w.PromptFeedback.BlockReason; isPromptBlockReason(br) && !candidatesHaveParts(w.Candidates) {
			out.StopReason = ir.StopContentFilter
			// 与流式同一处置：具体阻断原因串带出，不只留一个 content_filter 停因。
			notes = append(notes, codec.BlockReasonNote(br))
		}
		// prompt 级按类别安全评级：与流式同一处置、同一措辞。不以 blockReason 为前提，
		// 未拦截时的信息性评级同样报出。非流式 promptFeedback 只到达一次，直接就地报，
		// 不需像候选级那样先累计再在末尾统一 append。
		if n := len(w.PromptFeedback.SafetyRatings); n > 0 {
			notes = append(notes, codec.PromptSafetyRatingsDropNote(n))
		}
	}

	var calls int
	usedCallIDs := map[string]struct{}{}
	var malformedReason, malformedFinishMsg string
	var droppedCitations int
	var logprobs int
	var safetyRatings int
	var citationLicenses int
	var citationPublicationDates int
	var groundingSearch int
	var groundingRetrieval int
	var groundingSupportConfidence int
	var groundingSupportRenderedParts int
	var continuationTokens int
	for _, cand := range w.Candidates {
		if cand.Index != targetIdx {
			// r377oc：与 chat 非流式同口径——只有带 content 的被丢候选才计
			// 一路回答损失；finish-only 候选无正文可丢，不虚报。
			if cand.Content != nil {
				droppedIdx[cand.Index] = true
			}
			continue
		}
		if cand.FinishMessage != "" {
			notes = append(notes, codec.FinishDetailNote(cand.FinishMessage))
		}
		if cand.FinishReason != "" {
			sr := convertFinishReason(cand.FinishReason)
			if isGeminiMalformedFinishReason(cand.FinishReason) {
				malformedReason = cand.FinishReason
				malformedFinishMsg = cand.FinishMessage
			} else {
				malformedReason = ""
				malformedFinishMsg = ""
			}
			// sr 为空（FINISH_REASON_UNSPECIFIED）时不覆盖已判出的输入侧 blockReason 停因。
			if sr != "" {
				out.StopReason = sr
			}
			// 与流式同一处置、同一措辞：非安全类原枚举回带报出。
			if finishReasonNeedsNonSafetyNote(cand.FinishReason) {
				notes = append(notes, codec.FinishReasonNonSafetyNote(cand.FinishReason))
			}
		}
		// 来源标注（grounding/citation metadata）在候选级到达，映射成 ir.Citation
		// 后挂到本候选的文本块上；候选没有正文块可挂时计入丢弃、经注记报出。
		cits, citePartHints := candidateCitationsWithParts(cand)
		// 引用来源的 license：与流式同判据。在 Content==nil 提前 continue 之前先计，
		// 否则无正文块的候选携带的 license 会漏计。
		citationLicenses += countCitationLicenses(cand)
		// 引用来源的 publicationDate：与 license 同维同判据，同样在 continue 之前先计。
		citationPublicationDates += countCitationPublicationDates(cand)
		if cand.Content == nil {
			droppedCitations += len(cits)
			continue
		}
		textBlockIdx := -1
		partToIRText := map[int]int{}
		for partOrd, p := range cand.Content.Parts {
			// 与流式 decodeParts 同判据：已知内容会被转发的 part 上并列携带的
			// 未建模附属键，计数+记键名后经 DroppedPartAuxiliaryKeysNote 报出。
			if aux := p.auxiliaryUnknownKeys(); len(aux) > 0 {
				partAux++
				for _, k := range aux {
					partAuxKinds[k] = true
				}
			}
			switch {
			case p.FunctionCall != nil:
				calls++
				id := p.FunctionCall.ID
				if id == "" {
					for n := calls; ; n++ {
						cand := codec.SynthToolID(w.ResponseID, p.FunctionCall.Name, n)
						if _, taken := usedCallIDs[cand]; !taken {
							id = cand
							break
						}
					}
				} else {
					id = uniqueGeminiToolID(id, usedCallIDs)
				}
				usedCallIDs[id] = struct{}{}
				rawArgs := string(p.FunctionCall.Args)
				if rawArgs == "null" {
					rawArgs = ""
				}
				use := &ir.ToolUse{
					ID: id, Name: p.FunctionCall.Name, Input: rawArgs,
				}
				// 与流式同一处：签名挂在 functionCall part 自身。
				if p.ThoughtSignature != "" {
					use.Signature = p.ThoughtSignature
					use.SignatureFrom = Name
				}
				out.Content = append(out.Content, ir.Block{Type: ir.BlockToolUse, ToolUse: use})
				// 与流式同一处置：functionCall 与媒体同体时本分支先命中，
				// 纯媒体分支不再执行，丢弃必须报出 droppedResponseMediaNote。
				if p.InlineData != nil || p.FileData != nil {
					notes = append(notes, droppedResponseMediaNote(p))
				}
			case p.Thought:
				text := stripNulText(p.Text)
				if strings.ContainsRune(p.Text, 0) {
					nulParts++
				}
				out.Content = append(out.Content, ir.Block{Type: ir.BlockThinking, Thinking: &ir.Thinking{
					Text: text, Signature: p.ThoughtSignature, SignatureFrom: Name,
				}})
				// 与流式同一处置：thought 与媒体同体时本分支先命中，
				// 纯媒体分支不再执行，丢弃必须报出 droppedResponseMediaNote。
				if p.InlineData != nil || p.FileData != nil {
					notes = append(notes, droppedResponseMediaNote(p))
				}
			case p.Text != "":
				text := stripNulText(p.Text)
				if strings.ContainsRune(p.Text, 0) {
					nulParts++
				}
				if text != "" {
					if textBlockIdx < 0 {
						textBlockIdx = len(out.Content)
					}
					partToIRText[partOrd] = len(out.Content)
					out.Content = append(out.Content, ir.Block{Type: ir.BlockText, Text: text})
				}
				if p.ThoughtSignature != "" {
					out.Content = append(out.Content, ir.Block{Type: ir.BlockThinking, Thinking: &ir.Thinking{
						Signature: p.ThoughtSignature, SignatureFrom: Name,
					}})
				}
				// 同一 part 既带 text 又带媒体（inlineData/fileData）时，text 分支先
				// 命中，下面的纯媒体分支不再执行——媒体仍按「响应方向不转发」丢弃，但
				// 必须与纯媒体 part 同款报出 droppedResponseMediaNote（与流式 decodeParts
				// 同一处置）。否则这次丢弃静默无声：客户端只看到文字，分不清「模型没画」
				// 与「画了被我们丢了」。图像生成模型（gemini-2.5-flash-image 等）的收尾
				// part 可能文图同体，正是这条路径。
				if p.InlineData != nil || p.FileData != nil {
					notes = append(notes, droppedResponseMediaNote(p))
				}
			case p.InlineData != nil || p.FileData != nil:
				// 与流式同一处置、同一措辞。这个分支此前不存在，媒体 part
				// 落到 switch 外面被静默跳过——连「丢了」都不在代码里。
				notes = append(notes, droppedResponseMediaNote(p))
			case p.ThoughtSignature != "":
				if p.hasUnknownContent() {
					unknownParts++
					for _, k := range p.unknownKeys {
						unknownKinds[k] = true
					}
				}
				out.Content = append(out.Content, ir.Block{Type: ir.BlockThinking, Thinking: &ir.Thinking{
					Signature: p.ThoughtSignature, SignatureFrom: Name,
				}})
			default:
				// 未建模的 part 种类：与流式同一处置，计数+记种类名后报出。
				if p.hasUnknownContent() {
					unknownParts++
					for _, k := range p.unknownKeys {
						unknownKinds[k] = true
					}
				}
			}
		}
		if len(cits) > 0 {
			if textBlockIdx >= 0 {
				for i, cit := range cits {
					// 优先按官方 segment.partIndex 定位到该 Part 产出的文本块；
					// 未给 partIndex 时退回按 CitedText 包含关系定位；都不行
					// 才退回首个文本块（无范围标注的历史兜底行为）。
					target := -1
					if i < len(citePartHints) && citePartHints[i] >= 0 {
						if bi, ok := partToIRText[citePartHints[i]]; ok {
							target = bi
						}
					}
					if target < 0 && cit.CitedText != "" {
						for bi, b := range out.Content {
							if b.Type == ir.BlockText && strings.Contains(b.Text, cit.CitedText) {
								target = bi
								break
							}
						}
					}
					if target < 0 {
						target = textBlockIdx
					}
					out.Content[target].Citations = append(out.Content[target].Citations, cit)
				}
			} else {
				droppedCitations += len(cits)
			}
		}
		// 逐 token 对数概率：与流式同一载荷感知判据（hasGeminiLogProbsPayload），
		// 空壳对象不计数，避免假阳性 LogProbsDropNote（规则 a/b）。avgLogprobs
		// 标量均值同维独立回执：非 nil 即真载荷（0 是合法均值），同候选只计一次。
		if hasGeminiLogProbsPayload(cand.LogprobsResult) || cand.AvgLogprobs != nil {
			logprobs++
		}
		// 按类别内容安全评级：IR 无结构化槽位，探测计数报出（与流式同判据）。
		safetyRatings += len(cand.SafetyRatings)
		// Google Search 检索回执：IR 无槽位，探测真载荷计数报出（与流式同判据）。
		if groundingSearchPayload(cand.GroundingMetadata) {
			groundingSearch++
		}
		// 动态检索置信分：IR 无槽位，探测真载荷计数报出（与流式同判据）。
		if groundingRetrievalPayload(cand.GroundingMetadata) {
			groundingRetrieval++
		}
		// 接地分段逐源置信分：IR 无槽位，探测真载荷计数报出（与流式同判据）。
		if groundingSupportConfidencePayload(cand.GroundingMetadata) {
			groundingSupportConfidence++
		}
		// 接地分段渲染部件索引：IR 无槽位，探测真载荷计数报出（与流式同判据）。
		if groundingSupportRenderedPartsPayload(cand.GroundingMetadata) {
			groundingSupportRenderedParts++
		}
		// 续跑令牌：IR 无槽位，探测真载荷（非空串）计数报出（与流式同判据，规则 b）。
		// 空串/null 空壳不计（规则 a）；不以 finishReason=CONTINUATION 为前提。
		if cand.ContinuationToken != "" {
			continuationTokens++
		}
	}
	usableTool := hasUsableToolBlock(out.Content)
	if malformedReason != "" && !usableTool {
		return nil, notes, malformedFinishError(malformedReason, malformedFinishMsg)
	}
	if usableTool && (out.StopReason == "" || out.StopReason == ir.StopEndTurn) {
		out.StopReason = ir.StopToolUse
	}
	if len(droppedIdx) > 0 {
		notes = append(notes, codec.DroppedCandidatesNote(len(droppedIdx)))
	}
	if nulParts > 0 {
		notes = append(notes, codec.NulTextStripNote(nulParts))
	}
	if unknownParts > 0 {
		kinds := make([]string, 0, len(unknownKinds))
		for k := range unknownKinds {
			kinds = append(kinds, k)
		}
		sort.Strings(kinds)
		notes = append(notes, codec.DroppedUnknownPartsNote(kinds, unknownParts))
	}
	if partAux > 0 {
		kinds := make([]string, 0, len(partAuxKinds))
		for k := range partAuxKinds {
			kinds = append(kinds, k)
		}
		sort.Strings(kinds)
		notes = append(notes, codec.DroppedPartAuxiliaryKeysNote(kinds, partAux))
	}
	if droppedCitations > 0 {
		notes = append(notes, codec.DroppedCitationsNote(droppedCitations))
	}
	if logprobs > 0 {
		notes = append(notes, codec.LogProbsDropNote(logprobs))
	}
	if safetyRatings > 0 {
		notes = append(notes, codec.SafetyRatingsDropNote(safetyRatings))
	}
	if citationLicenses > 0 {
		notes = append(notes, codec.CitationLicenseDropNote(citationLicenses))
	}
	if citationPublicationDates > 0 {
		notes = append(notes, codec.CitationPublicationDateDropNote(citationPublicationDates))
	}
	if groundingSearch > 0 {
		notes = append(notes, codec.GroundingSearchDropNote(groundingSearch))
	}
	if groundingRetrieval > 0 {
		notes = append(notes, codec.GroundingRetrievalDropNote(groundingRetrieval))
	}
	if groundingSupportConfidence > 0 {
		notes = append(notes, codec.GroundingSupportConfidenceDropNote(groundingSupportConfidence))
	}
	if groundingSupportRenderedParts > 0 {
		notes = append(notes, codec.GroundingSupportRenderedPartsDropNote(groundingSupportRenderedParts))
	}
	if continuationTokens > 0 {
		notes = append(notes, codec.ContinuationTokenDropNote(continuationTokens))
	}
	return out, codec.DedupeNotes(notes), nil
}

func DecodeError(status int, header http.Header, body []byte) *ir.Error {
	var env wireErrorEnvelope
	// 字段类型不匹配不算「什么都没解到」：外层 body 已是合法 JSON，Go 的
	// 解码器记下类型错误后仍会解完其余键——message 写成数字时，解得好的
	// status 串与 RetryInfo 不能跟着一起丢：前者是归因，后者是退避依据。
	_ = json.Unmarshal(body, &env)
	if !wireErrorPresent(&env.Error) {
		// 不是本协议的错误结构：尽力从任意形状里挖消息，挖不到才回落状态码描述。
		return codec.WithRetryAfter(codec.WithParam(codec.FallbackError(status, body), body), header)
	}
	var out *ir.Error
	if env.Error.Message != "" || ((status == 0 || status == http.StatusOK) &&
		(env.Error.Code != 0 || env.Error.CodeStr != "" || env.Error.Status != "")) {
		out = convertError(status, &env.Error)
	} else {
		code := env.Error.Status
		if code == "" {
			code = env.Error.CodeStr
		}
		out = codec.SalvagedError(status, body, code)
		if out != nil {
			// 无 message 的 SalvagedError 同样保留体内 RetryInfo.retryDelay，
			// 交由下方 WithRetryAfter 与响应头取更早者。
			out.RetryAfter = retryInfoAt(env.Error.Details, time.Now())
		}
	}
	if out != nil && out.Param == "" {
		out.Param = fieldViolationParam(env.Error.Details)
	}
	// 本协议是四个里唯一把到期时刻放在体内的：google.rpc.RetryInfo。
	// convertError 已把体内 RetryInfo 写进 out.RetryAfter，WithRetryAfter
	// 再与头里的取更早者（本仓既有契约：头与体取更早）。
	return codec.WithRetryAfter(codec.WithParam(out, body), header)
}

// retryInfoAt 从 details 数组里取 RetryInfo.retryDelay 并换成绝对时刻。
//
// 只认 RetryInfo，不认 quotaResetDelay 与 message 里的 "per day" 文本：
// 前者是 Google 的官方 RPC 结构、稳定；后者是文本，上游改文案就静默失效，
// 而失效的方向是「又开始按默认值瞎猜」，无从察觉。
func retryInfoAt(details []wireErrorDetail, now time.Time) time.Time {
	for _, d := range details {
		if d.Type != retryInfoType || d.RetryDelay == "" {
			continue
		}
		delay, err := time.ParseDuration(d.RetryDelay)
		if err != nil || delay <= 0 {
			continue
		}
		at := now.Add(delay)
		// 与头解析走同一个可信性判据：体内的时长同样可能是坏数据。
		if ratelimit.Trustworthy(at, now) {
			return at
		}
	}
	return time.Time{}
}

// wireErrorPresent 与 chatWireErrorPresent / responses.wireErrorPresent 同口径：
// 只有 error 对象里真有 code/message/status/details 任一载荷才算错误，空对象 {} 不算。
func wireErrorPresent(e *wireError) bool {
	return e != nil && (e.Message != "" || e.Status != "" || e.Code != 0 || e.CodeStr != "" || len(e.Details) > 0)
}

func geminiErrorMessage(e *wireError, status int) string {
	if msg := codec.RefineMessage(e.Message); msg != "" {
		return msg
	}
	if e.Status != "" {
		return "upstream error: " + e.Status
	}
	if e.CodeStr != "" {
		return "upstream error: " + e.CodeStr
	}
	if status >= 400 {
		return codec.StatusMessage(status, nil)
	}
	return "upstream error"
}

// grpcCanonicalHTTP 按 google/rpc/code.proto 的官方 HTTP Mapping 注释把
// gRPC 规范码（1–16）换算成 (status 串, HTTP 状态码)。
// google.rpc.Status protojson 只有数值 code/message/details（没有 status
// 字符串字段），gRPC-Gateway EnumsAsInts 与代理也直接下发裸数值码。
func grpcCanonicalHTTP(code int) (string, int, bool) {
	switch code {
	case 1:
		return "CANCELLED", 499, true
	case 2:
		return "UNKNOWN", 500, true
	case 3:
		return "INVALID_ARGUMENT", 400, true
	case 4:
		return "DEADLINE_EXCEEDED", 504, true
	case 5:
		return "NOT_FOUND", 404, true
	case 6:
		return "ALREADY_EXISTS", 409, true
	case 7:
		return "PERMISSION_DENIED", 403, true
	case 8:
		return "RESOURCE_EXHAUSTED", 429, true
	case 9:
		return "FAILED_PRECONDITION", 400, true
	case 10:
		return "ABORTED", 409, true
	case 11:
		return "OUT_OF_RANGE", 400, true
	case 12:
		return "UNIMPLEMENTED", 501, true
	case 13:
		return "INTERNAL", 500, true
	case 14:
		return "UNAVAILABLE", 503, true
	case 15:
		return "DATA_LOSS", 500, true
	case 16:
		return "UNAUTHENTICATED", 401, true
	default:
		return "", 0, false
	}
}

// grpcCanonicalByName 把 protojson 规范枚举名（严格大写形式，如 "PERMISSION_DENIED"）
// 映射到 google/rpc/code.proto 的官方 HTTP 状态；OpenAI 风格小写字符串 code 不走此路。
func grpcCanonicalByName(name string) (string, int, bool) {
	if name == "" {
		return "", 0, false
	}
	for code := 1; code <= 16; code++ {
		n, h, _ := grpcCanonicalHTTP(code)
		if name == n {
			return n, h, true
		}
	}
	return "", 0, false
}

// fieldViolationParam 从 google.rpc.BadRequest 明细里取第一个非空 field，
// 与 renderErrorBody 把 err.Param 写进 fieldViolations[0].field 的出口对称。
func fieldViolationParam(details []wireErrorDetail) string {
	for _, d := range details {
		if d.Type != badRequestDetailType {
			continue
		}
		for _, fv := range d.FieldViolations {
			if f := strings.TrimSpace(fv.Field); f != "" {
				return f
			}
		}
	}
	return ""
}

func convertError(status int, e *wireError) *ir.Error {
	if e == nil {
		return ir.NewError(codec.KindForStatus(status, ""), status, "", "upstream error without detail")
	}
	msg := geminiErrorMessage(e, status)
	// 本协议的错误体自带 code，流内错误帧没有 HTTP 状态码可用，
	// 此时以体内的 code 为准（仅采信合法 HTTP 段；裸 gRPC 0–16 规范码
	// 不能当 HTTP StatusCode 外发）。details 里的 RetryInfo 流/非流同取，
	// 否则流内限流错误帧的 retryDelay 会整段丢失（R8-07）。
	retryAt := retryInfoAt(e.Details, time.Now())
	finish := func(err *ir.Error) *ir.Error {
		err.RetryAfter = retryAt
		if err.Param == "" {
			err.Param = fieldViolationParam(e.Details)
		}
		return err
	}
	if status == 0 || status == http.StatusOK {
		if e.Code >= 100 {
			status = e.Code
		}
		// 裸 gRPC 规范码（1–16，含 e.CodeStr 为 "8" 这类字符串数值的情形）
		// 换算成官方 HTTP 映射，既防止 status 留 0/200，也防止裸码泄漏成 StatusCode。
		grpcName, grpcHTTP, isGRPC := grpcCanonicalHTTP(e.Code)
		if isGRPC {
			status = grpcHTTP
		}
		// 流内帧优先按 status 串精确归类（CONTEXT_LENGTH_EXCEEDED / CONTENT_FILTER /
		// DEADLINE_EXCEEDED 不会被数值 HTTP code 的 KindForStatus 粗化成普通 400/504 upstream）。
		if k, ok := codec.KindForCode(e.Status); ok {
			// 数值 HTTP code 与 status 串分属 5xx / 4xx 两类冲突时以数值 HTTP 码为准，
			// 避免渲染出 500 配 invalid_request_error 这类自相矛盾信封。
			if status >= 400 && status <= 599 {
				wantStatus := codec.StatusForKind(k)
				if (status >= 500) != (wantStatus >= 500) {
					k = codec.KindForStatus(status, msg)
				}
			}
			return finish(ir.NewError(k, status, e.Status, msg))
		}
		if isGRPC {
			// status 串缺失或无法识别时按规范码的标准名查表归类，
			// 不再落进 KindFor(0, "", msg) 的 ErrUpstream 兜底。
			k, ok := codec.KindForCode(grpcName)
			if !ok {
				k = codec.KindForStatus(grpcHTTP, msg)
			}
			if k == ir.ErrInvalidRequest && codec.IsContextOverflow(msg) {
				k = ir.ErrContextExceeded
			}
			return finish(ir.NewError(k, status, grpcName, msg))
		}
		// protojson 规范枚举串 code（如 "PERMISSION_DENIED"、"UNAVAILABLE"）与数值 gRPC
		// 规范码同义：走同一官方 HTTP 映射，避免落进 StatusForKind 粗化成 401/500，
		// 或未收录枚举名留下 StatusCode=0/200 与空 Code。
		if grpcName, grpcHTTP, ok := grpcCanonicalByName(e.CodeStr); ok {
			k, kok := codec.KindForCode(grpcName)
			if !kok {
				k = codec.KindForStatus(grpcHTTP, msg)
			}
			if k == ir.ErrInvalidRequest && codec.IsContextOverflow(msg) {
				k = ir.ErrContextExceeded
			}
			return finish(ir.NewError(k, grpcHTTP, grpcName, msg))
		}
	}
	// OpenAI 兼容网关常把错误条件写进字符串 code（如 rate_limit_exceeded），
	// 此时没有 status 串或数值 code 可用，按 code 表归类并回填对应 HTTP 状态。
	if e.CodeStr != "" && e.Code == 0 {
		if k, ok := codec.KindForCode(e.CodeStr); ok {
			outStatus := status
			if outStatus == 0 || outStatus == http.StatusOK {
				outStatus = codec.StatusForKind(k)
			}
			return finish(ir.NewError(k, outStatus, e.CodeStr, msg))
		}
	}
	// 消息位上可能是被字符串化的下游错误体，取出里面的真消息再归类：
	// 上下文超限的判定要看消息文本，读到一串转义引号就判不出来了。
	// 状态串（RESOURCE_EXHAUSTED 之类）是流内错误帧唯一的分类依据：
	// 那里没有 HTTP 状态码，不看它限流就会被归成目标故障去冷却。
	return finish(ir.NewError(codec.KindFor(status, e.Status, msg), status, e.Status, msg))
}

// usageTierEcho 提取上游实际执行档位：Vertex 系响应常以 trafficType 回显
// （ON_DEMAND / ON_DEMAND_PRIORITY / ON_DEMAND_FLEX），与 Bifrost
// mapGeminiTrafficTypeToBifrost + 先 trafficType 后 serviceTier 的口径一致；
// trafficType 未识别或缺省时回落到 serviceTier 原值归一。
func usageTierEcho(u wireUsage) string {
	switch u.TrafficType {
	case "ON_DEMAND":
		return "default"
	case "ON_DEMAND_PRIORITY":
		return "priority"
	case "ON_DEMAND_FLEX":
		return "flex"
	}
	return normalizeServiceTier(u.ServiceTier)
}

// normalizeServiceTier 把 gemini 的档位回声归一进 IR 的原值口径。
// unspecified 是 enum 的零值（官方注「Default service tier, which is standard」），
// 与「上游没给这个字段」不可分，且不是任何客户端能识别的标准枚举值，故归零为
// 缺席，避免把陌生值原样透传给客户端；standard/flex/priority 原值保留，跨族映射
// 与「装不下就丢弃+注记」交由既有 codec.MapServiceTierEcho / TierEchoDropNote
// 处理（入站编码器在发送前已用 MapServiceTierEcho 映射过，回读时按原值收下）。
func normalizeServiceTier(s string) string {
	if s == "unspecified" {
		return ""
	}
	return s
}

func convertUsage(u wireUsage) (ir.Usage, int) {
	// 吸收 LiteLLM is_candidate_token_count_inclusive：部分上游把 thoughtsTokenCount
	// 包含在 candidatesTokenCount 内（此时 totalTokenCount == prompt + candidates + toolUse，
	// 不再单列加 thoughts）。满足该恒等式（且 total>0、0 < thoughts <= candidates）时
	// 不再二次加 thoughts，避免输出 token 与 total 重复计入；否则按官方四项和口径相加。
	outputTokens := u.CandidatesTokenCount + u.ThoughtsTokenCount
	if u.TotalTokenCount > 0 && u.ThoughtsTokenCount > 0 &&
		u.ThoughtsTokenCount <= u.CandidatesTokenCount &&
		u.TotalTokenCount == u.PromptTokenCount+u.CandidatesTokenCount+u.ToolUsePromptTokenCount {
		outputTokens = u.CandidatesTokenCount
	}
	out := ir.Usage{
		// 官方 toolUsePromptTokenCount 是「工具执行结果回喂模型作为输入」的
		// token（types.py 原文：results from tool executions, which are provided
		// back to the model as input），属于输入侧而非模型新生成的输出。
		// 官方恒等式 totalTokenCount = promptTokenCount + candidatesTokenCount
		// + toolUsePromptTokenCount + thoughtsTokenCount 也证明它是 prompt 之外的
		// 独立输入加项；Vercel convert-google-usage 同样把 input 记为
		// promptTokenCount + toolUsePromptTokenCount。IR 无独立工具输入槽位，
		// 按设计文档 §20.7.1 方案 A 并入新鲜输入 InputTokens。
		InputTokens:     u.PromptTokenCount + u.ToolUsePromptTokenCount,
		OutputTokens:    outputTokens,
		ReasoningTokens: u.ThoughtsTokenCount,
		CacheReadTokens: u.CachedContentTokens,
	}
	// promptTokenCount 含 cachedContentTokenCount（与 Chat Completions 的
	// prompt_tokens 同口径），减去缓存命中后即不含缓存的输入。上游数字不自洽
	// 时钳到 0，不出负数。
	out.InputTokens -= out.CacheReadTokens
	if out.InputTokens < 0 {
		out.InputTokens = 0
	}
	// 模态明细：把 gemini 按 TEXT/IMAGE/AUDIO/VIDEO 拆分的 token 归一进 IR 既有
	// 的模态槽位（与 chat prompt_tokens_details.image_tokens/text_tokens 同维，
	// 轮次41 已建槽位与持久化链）。IR 无对应槽位的（VIDEO 两侧、输出侧 IMAGE、
	// 缓存与工具用量的模态细分）计入第二返回值，由调用方经注记报出，不静默丢弃。
	var unmappable int
	for _, m := range u.PromptTokensDetails {
		switch m.Modality {
		case "TEXT":
			out.PromptTextTokens += m.TokenCount
		case "IMAGE":
			out.PromptImageTokens += m.TokenCount
		case "AUDIO":
			out.PromptAudioTokens += m.TokenCount
		default: // VIDEO / MODALITY_UNSPECIFIED / 未识别：IR 无输入视频槽位。
			unmappable++
		}
	}
	// 输出侧：Gemini API 用 responseTokensDetails、Vertex 用 candidatesTokensDetails
	// 指同一份输出明细，同一响应只会给其一，两者都读。
	for _, m := range u.CandidatesTokensDetails {
		unmappable += mapOutputModality(&out, m)
	}
	for _, m := range u.ResponseTokensDetails {
		unmappable += mapOutputModality(&out, m)
	}
	// 缓存与工具用量的模态细分：IR 只有缓存读取总量与并入输出的工具消耗总量，
	// 没有按模态的缓存/工具细分槽位，整组计数报出。
	unmappable += len(u.CacheTokensDetails) + len(u.ToolUsePromptTokensDetails)
	return out, unmappable
}

// mapOutputModality 把一条输出侧模态明细归一进 IR，返回无法归一的条数（0 或 1）。
// 输出侧 IR 只有文本与音频槽位；图片/视频输出（如 gemini 图像生成）无处安放。
func mapOutputModality(out *ir.Usage, m wireModalityTokenCount) int {
	switch m.Modality {
	case "TEXT":
		out.CompletionTextTokens += m.TokenCount
		return 0
	case "AUDIO":
		out.CompletionAudioTokens += m.TokenCount
		return 0
	default: // IMAGE / VIDEO / MODALITY_UNSPECIFIED / 未识别。
		return 1
	}
}

func convertFinishReason(s string) ir.StopReason {
	switch s {
	case "STOP":
		return ir.StopEndTurn
	case "MAX_TOKENS", "CONTINUATION":
		// CONTINUATION 是 Gemini Long Decode 单请求 token 上限截断（回合未完成，
		// google-genai types.py 与 Bifrost/new-api 同口径归 length/截断而非 STOP）。
		// 跨协议 IR 无 continuationToken 槽位，至少必须如实报截断并避免升格 tool_use。
		return ir.StopMaxTokens
	// 精确的安全拦截枚举列表（与 google-genai FinishReason 的安全族及 Model Armor 对齐）：
	// 只有这些枚举折成 content_filter（含 Model Armor 输出侧拦截），其余「模型/工具异常收尾」不得伪装成内容审查。
	case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII",
		"IMAGE_SAFETY", "IMAGE_PROHIBITED_CONTENT", "IMAGE_RECITATION", "MODEL_ARMOR":
		return ir.StopContentFilter
	case "FINISH_REASON_UNSPECIFIED", "":
		// 上游没给：留空由聚合层兜底，不能当成被拦截。
		return ""
	default:
		// OTHER / LANGUAGE / MALFORMED_* / IMAGE_OTHER / 未识别新枚举：非安全停因。
		// 若伴随可用工具块，Finish/非流式末尾会提升为 tool_use；MALFORMED_* 无可用
		// 工具块则由 malformedFinishError 直接报可重试 ErrUpstream。
		return ir.StopEndTurn
	}
}

// isGeminiMalformedFinishReason 判模型输出结构不合法族（MALFORMED_FUNCTION_CALL /
// MALFORMED_RESPONSE 等）。这类原因是可重试的上游生成异常而非内容审查。
func isGeminiMalformedFinishReason(s string) bool {
	return strings.HasPrefix(s, "MALFORMED_")
}

// malformedFinishError 构造 MALFORMED_* 无可用工具块时的可重试上游错误
// （对齐 Bifrost MalformedOutputError：502 + 小写枚举 code + finishMessage 原文）。
func malformedFinishError(reason, finishMessage string) *ir.Error {
	msg := "gemini returned " + reason + " with no usable output"
	if finishMessage != "" {
		msg += ": " + finishMessage
	}
	return ir.NewError(ir.ErrUpstream, 502, strings.ToLower(reason), msg)
}

func hasUsableToolBlock(blocks []ir.Block) bool {
	for _, b := range blocks {
		if b.Type == ir.BlockToolUse && b.ToolUse != nil && b.ToolUse.Name != "" {
			if b.ToolUse.Input == "" || json.Valid([]byte(b.ToolUse.Input)) {
				return true
			}
		}
	}
	return false
}

// isPromptBlockReason 判 promptFeedback.blockReason 是否是真实输入侧拦截值
// （BLOCK_REASON_UNSPECIFIED 只是占位空值，不算拦截）。
func isPromptBlockReason(br string) bool {
	return br != "" && br != "BLOCK_REASON_UNSPECIFIED"
}

func candidatesHaveParts(cands []wireCandidate) bool {
	for _, c := range cands {
		if c.Content != nil && len(c.Content.Parts) > 0 {
			return true
		}
	}
	return false
}

// finishReasonNeedsNonSafetyNote 判是否要为非安全类 finishReason 回带原枚举注记
// （FinishReasonNonSafetyNote）：正常 STOP / MAX_TOKENS / 空 / 8 个精确安全枚举不报。
func finishReasonNeedsNonSafetyNote(s string) bool {
	switch s {
	case "", "FINISH_REASON_UNSPECIFIED", "STOP", "MAX_TOKENS",
		"SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII",
		"IMAGE_SAFETY", "IMAGE_PROHIBITED_CONTENT", "IMAGE_RECITATION", "MODEL_ARMOR":
		return false
	default:
		return true
	}
}
