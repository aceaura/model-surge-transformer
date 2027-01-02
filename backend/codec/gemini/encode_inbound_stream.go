package gemini

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// inboundStreamEncoder 把 IR 事件流编码成 Gemini alt=sse 帧序列。
//
// 输出形状（与官方 python-genai / google-genai 客户端一致）：
//   - 每个正文/推理增量帧是一份完整 GenerateContentResponse，parts 里只带
//     本次增量片段（alt=sse 语义是 parts 增量拼接，不是累计全文）；
//   - functionCall 参数在 Gemini 线上不可分片：攒到 EvBlockStop（或断流兜底
//     Finish）一次性发完整 JSON 对象 args，不发出半截 JSON；
//   - 正常终止只在最后一帧发一次 finishReason（带 usageMetadata 与已暂存的
//     citationSources），全流 "finishReason" 唯一，且不带 [DONE]；
//   - 错误走 EvError 后立即发 {"error":...} 帧并封口（errored），后续事件与
//     Finish() 一律不再输出，绝不补正常终止帧。
type inboundStreamEncoder struct {
	errored      bool
	finished     bool
	terminalSent bool

	model       string
	messageID   string
	serviceTier string
	stopReason  ir.StopReason
	stopSeq     string
	usage       ir.Usage

	blockKind map[int]ir.BlockType
	skipIdx   map[int]bool
	tools     map[int]*streamToolBuf
	// toolClosed 记录已收到 EvBlockStop 但仍在 tools 里等待按 IR 块序刷出的工具下标。
	toolClosed map[int]bool
	// thoughts 暂存各思考块的正文与签名，块收尾时合成一个
	// {text, thought:true, thoughtSignature} part，避免把签名拆成孤立 part。
	thoughts     map[int]*thoughtStreamBuf
	thoughtOrder []int

	sawText       bool
	cites         []wireCitationSource
	seenCiteURI   map[string]bool
	citeTextByURL map[string]bool
	droppedCites  int

	notes []string

	droppedImages, droppedFiles    int
	droppedDocCtx, droppedDocCites int
	droppedServerCalls             int
	droppedServerResults           int
	droppedUploads                 int
	droppedRedacted                int
	droppedRefusals                int
	badToolArgs                    int
	customToolDowngraded           int
	contentChannel                 int
	toolCallerDropped              int
	toolRespCallerDropped          int
	droppedContainer               bool
	droppedAudio                   bool
	sawDiagnostics                 bool
	sawContextManagement           bool
	sawPromptCacheDiag             bool
	sawModeration                  bool
	sawClientMetadata              bool
	droppedStopDetails             bool
	// droppedCacheDetails 缓存写入 TTL 明细（anthropic 专属维度）被丢标记：
	// 本协议 usageMetadata 没有 5m/1h 细分槽位，写入总量仍完整保留（并进
	// promptTokenCount）。判据与非流式 DescribeResponseCacheDetailsLoss 同源
	// （CacheWriteDetailsKnown），措辞共用 CacheCreationDetailsDropNote（规则 b/c）。
	droppedCacheDetails bool
}

type thoughtStreamBuf struct {
	text    strings.Builder
	sig     string
	sigFrom string
}

type streamToolBuf struct {
	name   string
	id     string
	sig    string
	args   strings.Builder
	custom bool
}

func newInboundStreamEncoder() *inboundStreamEncoder {
	return &inboundStreamEncoder{
		blockKind:     map[int]ir.BlockType{},
		skipIdx:       map[int]bool{},
		tools:         map[int]*streamToolBuf{},
		toolClosed:    map[int]bool{},
		thoughts:      map[int]*thoughtStreamBuf{},
		seenCiteURI:   map[string]bool{},
		citeTextByURL: map[string]bool{},
	}
}

func (e *inboundStreamEncoder) Encode(ev ir.Event) ([][]byte, error) {
	// terminalFrame 已携带 finishReason（含 usage），发出后同样封口，不再漏出迟到内容帧。
	if e.errored || e.finished || e.terminalSent {
		return nil, nil
	}
	pre, err := e.flushThoughtBefore(ev)
	if err != nil {
		return nil, err
	}
	out, err := e.encodeEvent(ev)
	return append(pre, out...), nil
}

func (e *inboundStreamEncoder) encodeEvent(ev ir.Event) ([][]byte, error) {
	switch ev.Type {
	case ir.EvMessageStart:
		if ev.Model != "" {
			e.model = ev.Model
		}
		if ev.MessageID != "" {
			e.messageID = ev.MessageID
		}
		e.mergeMetaEvents(ev)
		return nil, nil

	case ir.EvBlockStart:
		kind := ir.BlockText
		if ev.Block != nil {
			kind = ev.Block.Type
		}
		e.blockKind[ev.Index] = kind
		switch kind {
		case ir.BlockImage:
			e.droppedImages++
			e.countDocConfig(ev.Block)
			e.skipIdx[ev.Index] = true
			return nil, nil
		case ir.BlockAudio, ir.BlockDocument, ir.BlockFile:
			e.droppedFiles++
			e.countDocConfig(ev.Block)
			e.skipIdx[ev.Index] = true
			return nil, nil
		case ir.BlockServerToolUse:
			e.droppedServerCalls++
			e.skipIdx[ev.Index] = true
			return nil, nil
		case ir.BlockWebSearchToolResult:
			e.droppedServerResults++
			e.skipIdx[ev.Index] = true
			return nil, nil
		case ir.BlockContainerUpload:
			e.droppedUploads++
			e.skipIdx[ev.Index] = true
			return nil, nil
		case ir.BlockRefusal:
			// 拒绝块折成普通文本 part：正文保留、独立 refusal 形态丢失，与非流式
			// DescribeResponseRefusalLoss 同源计数。
			e.droppedRefusals++
			return nil, nil
		case ir.BlockThinking:
			if ev.Block != nil && ev.Block.Thinking != nil {
				if ev.Block.Thinking.Redacted {
					e.droppedRedacted++
					e.skipIdx[ev.Index] = true
					return nil, nil
				}
				if ev.Block.Thinking.ContentChannel {
					e.contentChannel++
				}
				if ev.Block.Thinking.Signature != "" {
					e.storeThoughtSig(ev.Index, ev.Block.Thinking.Signature, ev.Block.Thinking.SignatureFrom)
				}
			}
			return nil, nil
		case ir.BlockToolUse:
			buf := &streamToolBuf{}
			if ev.Block != nil && ev.Block.ToolUse != nil {
				u := ev.Block.ToolUse
				buf.name, buf.id = u.Name, u.ID
				if u.Kind == ir.ToolCustom {
					// Gemini functionCall.args is a JSON object (Struct): custom
					// free-form input is wrapped as {"input":...} like non-stream ObjectInput.
					buf.custom = true
					e.customToolDowngraded++
				}
				a, r := codec.ToolProvenanceDropShape(u, Name)
				if a {
					e.toolCallerDropped++
				}
				if r {
					e.toolRespCallerDropped++
				}
				if u.Signature != "" {
					note, drop := codec.ForeignToolSignature(u.Signature, u.SignatureFrom, Name, true)
					if drop {
						e.notes = append(e.notes, note)
					} else {
						buf.sig = u.Signature
					}
				}
			}
			e.tools[ev.Index] = buf
			return nil, nil
		case ir.BlockOpaque:
			wt, from := "", ""
			if ev.Block != nil && ev.Block.Opaque != nil {
				wt, from = ev.Block.Opaque.WireType, ev.Block.Opaque.From
			}
			return nil, fmt.Errorf(
				"cannot stream opaque part %q produced by protocol %q into %s: opaque parts are not part of gemini response decoding", wt, from, Name)
		}
		return nil, nil

	case ir.EvTextDelta:
		if e.skipIdx[ev.Index] || ev.Text == "" {
			return nil, nil
		}
		e.sawText = true
		return e.frameParts([]wirePart{{Text: ev.Text}})

	case ir.EvThinkingDelta:
		if e.skipIdx[ev.Index] || ev.Text == "" {
			return nil, nil
		}
		e.thoughtBuf(ev.Index).text.WriteString(ev.Text)
		return nil, nil

	case ir.EvSigDelta:
		if e.skipIdx[ev.Index] || ev.Text == "" {
			return nil, nil
		}
		if e.blockKind[ev.Index] == ir.BlockThinking {
			e.storeThoughtSig(ev.Index, ev.Text, ev.SignatureFrom)
			return nil, nil
		}
		return e.emitSig(ev.Text, ev.SignatureFrom)

	case ir.EvToolInput:
		if e.skipIdx[ev.Index] || ev.Text == "" {
			return nil, nil
		}
		buf, ok := e.tools[ev.Index]
		if !ok {
			buf = &streamToolBuf{}
			e.tools[ev.Index] = buf
		}
		buf.args.WriteString(ev.Text)
		return nil, nil

	case ir.EvCitation:
		for _, c := range ev.Citations {
			if !c.Portable() {
				e.droppedCites++
				continue
			}
			if c.CitedText != "" {
				e.citeTextByURL[c.URL] = true
			}
			if !e.seenCiteURI[c.URL] {
				e.seenCiteURI[c.URL] = true
				e.cites = append(e.cites, wireCitationSource{URI: c.URL, Title: c.Title})
			}
		}
		return nil, nil

	case ir.EvBlockStop:
		if _, ok := e.tools[ev.Index]; ok {
			if e.toolClosed == nil {
				e.toolClosed = map[int]bool{}
			}
			e.toolClosed[ev.Index] = true
			return e.r299wAFlushClosedToolPrefix()
		}
		return nil, nil

	case ir.EvMessageDelta:
		if ev.Audio != nil {
			e.droppedAudio = true
		}
		if ev.StopReason != "" {
			e.stopReason = ev.StopReason
		}
		if ev.StopSequence != "" {
			e.stopSeq = ev.StopSequence
		}
		if ev.ServiceTier != "" {
			e.serviceTier = ev.ServiceTier
		}
		e.mergeMetaEvents(ev)
		return nil, nil

	case ir.EvMessageStop:
		out, err := e.flushAllTools()
		if err != nil {
			return out, err
		}
		term, err := e.terminalFrame()
		if err != nil {
			return out, err
		}
		return append(out, term...), nil

	case ir.EvError:
		e.errored = true
		return RenderStreamError(ev.Err), nil
	}
	return nil, nil
}

func (e *inboundStreamEncoder) mergeMetaEvents(ev ir.Event) {
	if ev.Usage != nil {
		ir.MergeUsage(&e.usage, *ev.Usage)
		ir.MergeDeltaPromptUsage(&e.usage, *ev.Usage, ev.DeltaPromptUsageMask)
		if ev.Usage.CacheWriteDetailsKnown {
			e.droppedCacheDetails = true
		}
	}
	if ev.ServiceTier != "" {
		e.serviceTier = ev.ServiceTier
	}
	if ev.Container != nil {
		e.droppedContainer = true
	}
	if ev.Audio != nil {
		e.droppedAudio = true
	}
	if len(ev.AnthropicDiagnostics) > 0 && string(ev.AnthropicDiagnostics) != "null" {
		e.sawDiagnostics = true
	}
	if len(ev.AnthropicContextManagement) > 0 && string(ev.AnthropicContextManagement) != "null" {
		e.sawContextManagement = true
	}
	if len(ev.PromptCacheDiagnostics) > 0 && string(ev.PromptCacheDiagnostics) != "null" {
		e.sawPromptCacheDiag = true
	}
	if len(ev.Moderation) > 0 && string(ev.Moderation) != "null" {
		e.sawModeration = true
	}
	if len(ev.Metadata) > 0 {
		e.sawClientMetadata = true
	}
	if ev.StopDetails != nil {
		e.droppedStopDetails = true
	}
}

func (e *inboundStreamEncoder) countDocConfig(b *ir.Block) {
	if b == nil || b.Media == nil {
		return
	}
	if b.Media.Context != "" {
		e.droppedDocCtx++
	}
	if b.Media.CitationsEnabled != nil {
		e.droppedDocCites++
	}
}

func (e *inboundStreamEncoder) thoughtBuf(idx int) *thoughtStreamBuf {
	if buf, ok := e.thoughts[idx]; ok {
		return buf
	}
	buf := &thoughtStreamBuf{}
	e.thoughts[idx] = buf
	e.thoughtOrder = append(e.thoughtOrder, idx)
	return buf
}

func (e *inboundStreamEncoder) storeThoughtSig(idx int, sig, from string) {
	note, drop := codec.ForeignEventSignature(sig, from, Name)
	if drop {
		e.notes = append(e.notes, note)
		return
	}
	buf := e.thoughtBuf(idx)
	buf.sig = sig
	buf.sigFrom = from
}

func (e *inboundStreamEncoder) flushThoughtIdx(idx int) ([][]byte, error) {
	buf, ok := e.thoughts[idx]
	if !ok {
		return nil, nil
	}
	delete(e.thoughts, idx)
	for i, id := range e.thoughtOrder {
		if id == idx {
			e.thoughtOrder = append(e.thoughtOrder[:i], e.thoughtOrder[i+1:]...)
			break
		}
	}
	if buf.text.Len() == 0 && buf.sig == "" {
		return nil, nil
	}
	return e.frameParts([]wirePart{{
		Text:             buf.text.String(),
		Thought:          true,
		ThoughtSignature: buf.sig,
	}})
}

func (e *inboundStreamEncoder) flushAllThoughts() ([][]byte, error) {
	if len(e.thoughtOrder) == 0 {
		return nil, nil
	}
	idxs := append([]int(nil), e.thoughtOrder...)
	var out [][]byte
	for _, idx := range idxs {
		fs, err := e.flushThoughtIdx(idx)
		if err != nil {
			return out, err
		}
		out = append(out, fs...)
	}
	return out, nil
}

// flushThoughtBefore 在后续会产生其它 part 或终止帧的事件前，把缓冲中的思考
// part 按序刷出，保证思考仍排在后续文本/工具之前，且不跨块粘连。
func (e *inboundStreamEncoder) flushThoughtBefore(ev ir.Event) ([][]byte, error) {
	switch ev.Type {
	case ir.EvBlockStart, ir.EvTextDelta, ir.EvMessageStop, ir.EvError:
		return e.flushAllThoughts()
	case ir.EvBlockStop:
		return e.flushThoughtIdx(ev.Index)
	}
	return nil, nil
}

func (e *inboundStreamEncoder) emitSig(sig, from string) ([][]byte, error) {
	note, drop := codec.ForeignEventSignature(sig, from, Name)
	if drop {
		e.notes = append(e.notes, note)
		return nil, nil
	}
	// 只带 thoughtSignature 的 thought part：本族 streamDecoder 在 p.Thought
	// 分支里对非空 ThoughtSignature 产出 EvSigDelta，落回当前打开的推理块。
	return e.frameParts([]wirePart{{Thought: true, ThoughtSignature: sig}})
}

func (e *inboundStreamEncoder) frameParts(parts []wirePart) ([][]byte, error) {
	return e.marshalResponse(wireResponse{
		Candidates:   []wireCandidate{{Index: 0, Content: &wireContent{Role: roleModel, Parts: parts}}},
		ModelVersion: e.model,
		ResponseID:   e.messageID,
	})
}

func (e *inboundStreamEncoder) flushTools(indices []int) ([][]byte, error) {
	var parts []wirePart
	for _, idx := range indices {
		buf, ok := e.tools[idx]
		if !ok {
			continue
		}
		delete(e.tools, idx)
		var raw []byte
		if buf.custom {
			raw = ir.MarshalCustomInput(buf.args.String())
		} else {
			raw = bytes.TrimSpace([]byte(buf.args.String()))
			if len(raw) == 0 {
				raw = []byte("{}")
			}
		}
		args, okNorm := ir.NormalizeToolInput(raw)
		if !okNorm {
			e.badToolArgs++
		}
		part := wirePart{FunctionCall: &wireFunctionCall{
			Name: buf.name, Args: args, ID: buf.id,
		}}
		if buf.sig != "" {
			part.ThoughtSignature = buf.sig
		}
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		return nil, nil
	}
	return e.frameParts(parts)
}

// r299wAFlushClosedToolPrefix 按 IR 块下标升序刷出已闭合工具的连续前缀。
// Gemini 并行 functionCall 的先后顺序必须与后续 functionResponse 位置一一对应
// （非流式与 anthropic/chat/responses 出站均按块序输出），若上游乱序闭合工具块
// （先闭 index 大的 beta 再闭 index 小的 alpha），不能在 beta 的 EvBlockStop 就把它
// 抢先发给 Gemini 客户端，否则并行函数调用顺序被反转。顺序闭合的单工具/前缀仍立即
// 刷出，不增加任何首包延迟；断流残留由 flushAllTools 兜底。
func (e *inboundStreamEncoder) r299wAFlushClosedToolPrefix() ([][]byte, error) {
	if len(e.tools) == 0 || len(e.toolClosed) == 0 {
		return nil, nil
	}
	indices := make([]int, 0, len(e.tools))
	for idx := range e.tools {
		indices = append(indices, idx)
	}
	sort.Ints(indices)
	var ready []int
	for _, idx := range indices {
		if !e.toolClosed[idx] {
			break
		}
		ready = append(ready, idx)
	}
	if len(ready) == 0 {
		return nil, nil
	}
	for _, idx := range ready {
		delete(e.toolClosed, idx)
	}
	return e.flushTools(ready)
}

func (e *inboundStreamEncoder) flushAllTools() ([][]byte, error) {
	if len(e.tools) == 0 {
		return nil, nil
	}
	indices := make([]int, 0, len(e.tools))
	for idx := range e.tools {
		indices = append(indices, idx)
	}
	sort.Ints(indices)
	return e.flushTools(indices)
}

func (e *inboundStreamEncoder) terminalFrame() ([][]byte, error) {
	if e.terminalSent {
		return nil, nil
	}
	e.terminalSent = true
	stop := e.stopReason
	if stop == "" {
		stop = ir.StopEndTurn
	}
	cand := wireCandidate{Index: 0, FinishReason: encodeFinishReason(stop)}
	if len(e.cites) > 0 && e.sawText {
		cand.CitationMetadata = &wireCitationMetadata{CitationSources: e.cites}
	}
	w := wireResponse{
		Candidates:    []wireCandidate{cand},
		UsageMetadata: encodeUsageMetadata(e.usage, mappedTierEcho(e.serviceTier)),
		ModelVersion:  e.model,
		ResponseID:    e.messageID,
	}
	return e.marshalResponse(w)
}

func (e *inboundStreamEncoder) marshalResponse(w wireResponse) ([][]byte, error) {
	data, err := json.Marshal(w)
	if err != nil {
		return nil, err
	}
	return [][]byte{codec.EncodeFrame("", data)}, nil
}

func (e *inboundStreamEncoder) Finish() [][]byte {
	if e.finished {
		return nil
	}
	e.finished = true
	if e.errored || e.terminalSent {
		return nil
	}
	out, err := e.flushAllThoughts()
	if err != nil {
		return out
	}
	toolsOut, err := e.flushAllTools()
	out = append(out, toolsOut...)
	if err != nil {
		return out
	}
	term, err := e.terminalFrame()
	if err != nil {
		return out
	}
	return append(out, term...)
}

// Notes 实现 codec.StreamNotes。纯查询不改接收者状态，重复调用返回同一结论。
func (e *inboundStreamEncoder) Notes() []string {
	notes := append([]string(nil), e.notes...)
	if e.droppedImages > 0 || e.droppedFiles > 0 {
		notes = append(notes, codec.MediaOutputDropNote(e.droppedImages, e.droppedFiles))
	}
	if e.droppedDocCtx > 0 || e.droppedDocCites > 0 {
		notes = append(notes, codec.DocumentConfigDropNote(e.droppedDocCtx, e.droppedDocCites))
	}
	if e.droppedServerCalls > 0 || e.droppedServerResults > 0 {
		notes = append(notes, codec.ServerToolDropNote(e.droppedServerCalls, e.droppedServerResults))
	}
	droppedCites := e.droppedCites
	if len(e.cites) > 0 && !e.sawText {
		droppedCites += len(e.cites)
	}
	if droppedCites > 0 {
		notes = append(notes, codec.CitationDropNote(droppedCites))
	}
	if e.sawText {
		citeTextDropped := 0
		for _, cs := range e.cites {
			if e.citeTextByURL[cs.URI] {
				citeTextDropped++
			}
		}
		if citeTextDropped > 0 {
			notes = append(notes, codec.CitationCitedTextDropNote(citeTextDropped))
		}
	}
	if e.badToolArgs > 0 {
		notes = append(notes, ir.RewrapNote(e.badToolArgs))
	}
	if e.customToolDowngraded > 0 {
		notes = append(notes, codec.CustomToolDowngradeNote(e.customToolDowngraded))
	}
	if e.droppedContainer {
		notes = append(notes, codec.ContainerDropNote())
	}
	if e.droppedAudio {
		notes = append(notes, codec.AudioOutputDropNote())
	}
	if e.sawDiagnostics {
		notes = append(notes, codec.ResponseAnthropicDiagnosticsDropNote())
	}
	if e.sawContextManagement {
		notes = append(notes, codec.ResponseAnthropicContextManagementDropNote())
	}
	if e.droppedUploads > 0 {
		notes = append(notes, codec.ContainerUploadDropNote(e.droppedUploads))
	}
	if e.droppedRedacted > 0 {
		notes = append(notes, codec.RedactedDropNote(e.droppedRedacted))
	}
	if e.contentChannel > 0 {
		notes = append(notes, codec.ContentChannelCrossFamilyNote(e.contentChannel))
	}
	if e.toolCallerDropped > 0 {
		notes = append(notes, codec.ResponseToolCallerDropNote(e.toolCallerDropped))
	}
	if e.toolRespCallerDropped > 0 {
		notes = append(notes, codec.ResponseToolRespCallerDropNote(e.toolRespCallerDropped))
	}
	// 缓存写入 TTL 明细（5m/1h）本协议 usageMetadata 无槽位：非流式已按
	// DescribeResponseCacheDetailsLoss 报出，流式此前静默——这里补齐，判据与
	// 非流式同源（CacheWriteDetailsKnown）、措辞一致（规则 b/c）。gemini 终止帧
	// 恒带 usageMetadata，无客户端 opt-in 门控，不需要 chat 式 suppressUsageFrame 守卫。
	if e.droppedCacheDetails {
		notes = append(notes, codec.CacheCreationDetailsDropNote())
	}
	if dims := codec.UsageDropDims(&e.usage, Name); len(dims) > 0 {
		notes = append(notes, codec.UsageDetailDropNote(dims))
	}
	notes = append(notes, codec.DescribeResponseTierLoss(&ir.Response{ServiceTier: e.serviceTier}, Name)...)
	notes = append(notes, codec.DescribeResponseStopReasonLoss(e.stopReason, Name)...)
	notes = append(notes, codec.DescribeResponseStopSequenceLoss(e.stopReason, e.stopSeq, Name)...)
	if e.droppedStopDetails {
		notes = append(notes, codec.ResponseStopDetailsDropNote())
	}
	if e.sawPromptCacheDiag {
		notes = append(notes, codec.ResponsePromptCacheDiagnosticsDropNote())
	}
	if e.sawModeration {
		notes = append(notes, codec.ResponseModerationDropNote())
	}
	if e.sawClientMetadata {
		notes = append(notes, codec.ResponseClientMetadataDropNote())
	}
	if e.droppedRefusals > 0 {
		notes = append(notes, codec.ResponseRefusalMergeNote(e.droppedRefusals))
	}
	return codec.DedupeNotes(notes)
}
