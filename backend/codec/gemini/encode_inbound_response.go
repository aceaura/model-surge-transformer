package gemini

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// wireErrOut / wireErrDetailOut 用于渲染面向 Gemini 客户端的错误信封。
// 官方错误体是 {"error":{code,message,status,details?}}；details 里可放
// google.rpc.BadRequest 的 fieldViolations（承载 param）与 google.rpc.RetryInfo
// 的 retryDelay（承载重试等待时长）。
type wireErrDetailOut struct {
	Type            string               `json:"@type,omitempty"`
	RetryDelay      string               `json:"retryDelay,omitempty"`
	FieldViolations []wireFieldViolation `json:"fieldViolations,omitempty"`
}

type wireFieldViolation struct {
	Field       string `json:"field,omitempty"`
	Description string `json:"description,omitempty"`
}

type wireErrOut struct {
	Code    int                `json:"code,omitempty"`
	Message string             `json:"message"`
	Status  string             `json:"status,omitempty"`
	Details []wireErrDetailOut `json:"details,omitempty"`
}

type wireErrEnvelopeOut struct {
	Error wireErrOut `json:"error"`
}

// rpcStatusForKind 给出错误对应的 google.rpc Code 状态串。
func rpcStatusForKind(kind ir.ErrorKind, httpStatus int) string {
	switch kind {
	case ir.ErrInvalidRequest:
		return "INVALID_ARGUMENT"
	case ir.ErrContextExceeded:
		// google.rpc 无独立上下文超限码，超限在 Gemini 官方也报 INVALID_ARGUMENT
		// （HTTP 400）；流内帧若省略 code 需靠 CONTEXT_LENGTH_EXCEEDED 才能还原
		// 本服务分类，故流内由 renderErrorBody 单独选串。
		return "INVALID_ARGUMENT"
	case ir.ErrContentFilter:
		return "INVALID_ARGUMENT"
	case ir.ErrAuth:
		if httpStatus == 403 {
			return "PERMISSION_DENIED"
		}
		return "UNAUTHENTICATED"
	case ir.ErrNotFound:
		return "NOT_FOUND"
	case ir.ErrRateLimit:
		return "RESOURCE_EXHAUSTED"
	case ir.ErrTimeout:
		return "DEADLINE_EXCEEDED"
	case ir.ErrCanceled:
		return "CANCELLED"
	default:
		switch httpStatus {
		case 503:
			return "UNAVAILABLE"
		case 504:
			return "DEADLINE_EXCEEDED"
		}
		return "INTERNAL"
	}
}

// streamCodeForStatus 给流内错误信封一个非零 gRPC 规范 HTTP code。
// 官方 google-genai SDK 在 request_streamed 里直接调 APIError.raise_error(code)，
// code 缺失（None）会让 400 <= status_code 抛 TypeError 而非 APIError。
// 分类精确性改由本族 convertError 优先读 status 串（KindForCode）保证。
func streamCodeForStatus(rpcStatus string, fallback int) int {
	switch rpcStatus {
	case "INVALID_ARGUMENT":
		return 400
	case "UNAUTHENTICATED":
		return 401
	case "PERMISSION_DENIED":
		return 403
	case "NOT_FOUND":
		return 404
	case "RESOURCE_EXHAUSTED":
		return 429
	case "DEADLINE_EXCEEDED":
		return 504
	case "CANCELLED":
		return 499
	case "UNAVAILABLE":
		return 503
	case "CONTEXT_LENGTH_EXCEEDED", "CONTENT_FILTER":
		return 400
	case "INTERNAL":
		if fallback >= 500 && fallback < 600 {
			return fallback
		}
		return 500
	}
	if fallback >= 400 {
		return fallback
	}
	return 500
}

// renderErrorBody 构造错误信封字节。forStream=true 时保留非标准细分 status 串
// （CONTEXT_LENGTH_EXCEEDED / CONTENT_FILTER）供本族解码器无损归类，同时写出
// 非零数值 code 满足官方 google-genai 流内 APIError.raise_error(code) 契约。
func renderErrorBody(err *ir.Error, forStream bool) (int, []byte) {
	if err == nil {
		err = ir.NewError(ir.ErrInternal, 500, "", "unknown error")
	}
	status := err.StatusCode
	if status < 400 {
		status = codec.StatusForKind(err.Kind)
	}
	rpcStatus := rpcStatusForKind(err.Kind, status)
	code := status
	if forStream {
		switch err.Kind {
		case ir.ErrContextExceeded:
			rpcStatus = "CONTEXT_LENGTH_EXCEEDED"
		case ir.ErrContentFilter:
			rpcStatus = "CONTENT_FILTER"
		case ir.ErrTimeout:
			rpcStatus = "DEADLINE_EXCEEDED"
		case ir.ErrCanceled:
			rpcStatus = "CANCELLED"
		case ir.ErrInvalidRequest, ir.ErrAuth, ir.ErrNotFound, ir.ErrRateLimit:
			if status == 413 || status == 408 || status == 425 || status == 402 {
				switch err.Kind {
				case ir.ErrInvalidRequest:
					rpcStatus = "INVALID_ARGUMENT"
				case ir.ErrAuth:
					rpcStatus = "UNAUTHENTICATED"
				case ir.ErrRateLimit:
					rpcStatus = "RESOURCE_EXHAUSTED"
				}
			}
		default:
			if rpcStatus != "UNAVAILABLE" {
				rpcStatus = "INTERNAL"
			}
		}
		code = streamCodeForStatus(rpcStatus, status)
	}

	// google.rpc.BadRequest 只在确有字段级违规（err.Param 非空）时下发：它声明
	// 「请求本身有错」。给限流/鉴权/上游 5xx 这类无 Param 的错误凭空挂一个空的
	// BadRequest（无 fieldViolations）会误导按 details 分流的客户端把可重试的
	// RESOURCE_EXHAUSTED / UNAVAILABLE 当成需要改请求的 INVALID_ARGUMENT。
	// 官方 google API 也不会给非 BadRequest 错误附 BadRequest 明细。无明细时
	// details 整体省略（omitempty），不伪造空数组成员。
	var details []wireErrDetailOut
	if err.Param != "" {
		details = append(details, wireErrDetailOut{
			Type: "type.googleapis.com/google.rpc.BadRequest",
			FieldViolations: []wireFieldViolation{{
				Field: err.Param, Description: err.Message,
			}},
		})
	}
	if !err.RetryAfter.IsZero() {
		if d := time.Until(err.RetryAfter); d > 0 {
			details = append(details, wireErrDetailOut{
				Type: retryInfoType, RetryDelay: protoDurationSeconds(d.Round(time.Millisecond)),
			})
		}
	}
	body, merr := json.Marshal(wireErrEnvelopeOut{Error: wireErrOut{
		Code: code, Message: err.Message, Status: rpcStatus, Details: details,
	}})
	if merr != nil {
		return status, []byte(`{"error":{"message":"internal error","status":"INTERNAL"}}`)
	}
	return status, body
}

// RenderError 渲染面向 Gemini 客户端的非流式错误响应。
func RenderError(err *ir.Error) (int, []byte) {
	return renderErrorBody(err, false)
}

// protoDurationSeconds 把非负时长格式化成 google.protobuf.Duration 的 JSON 形态。
//
// 规范（protojson）只认「十进制秒 + s 后缀」，如 "90s"、"1.25s"；Go 的
// Duration.String() 对 ≥1 分钟的时长会产出 "1m30s"，protojson 解析器会直接拒收。
func protoDurationSeconds(d time.Duration) string {
	if d < 0 {
		d = -d
	}
	secs := int64(d / time.Second)
	ms := int64((d % time.Second) / time.Millisecond)
	if ms == 0 {
		return strconv.FormatInt(secs, 10) + "s"
	}
	frac := strconv.FormatInt(ms+1000, 10)[1:]
	frac = strings.TrimRight(frac, "0")
	return strconv.FormatInt(secs, 10) + "." + frac + "s"
}

// RenderStreamError 渲染面向 Gemini 客户端的流内错误帧（alt=sse data 帧，
// 无 [DONE]、无 finishReason——finishReason 在本服务输出里只作正常终止标志）。
func RenderStreamError(err *ir.Error) [][]byte {
	_, body := renderErrorBody(err, true)
	return [][]byte{codec.EncodeFrame("", body)}
}

func (inboundCodec) EncodeResponseLossy(resp *ir.Response) ([]byte, []string, error) {
	body, extraNotes, err := buildResponseBody(resp)
	if err != nil {
		return nil, nil, err
	}
	notes := codec.DescribeResponseSignatureLoss(resp, Name, true)
	notes = append(notes, codec.DescribeResponseToolSignatureLoss(resp, Name, true)...)
	if images, files := codec.CountResponseMedia(resp); images > 0 || files > 0 {
		notes = append(notes, codec.MediaOutputDropNote(images, files))
	}
	if ctx, cites := codec.CountResponseDocConfig(resp); ctx > 0 || cites > 0 {
		notes = append(notes, codec.DocumentConfigDropNote(ctx, cites))
	}
	if calls, results := codec.CountResponseServerTools(resp); calls > 0 || results > 0 {
		notes = append(notes, codec.ServerToolDropNote(calls, results))
	}
	if n := codec.CountResponseNonPortableCitations(resp) + extraNotes.citationsDropped; n > 0 {
		notes = append(notes, codec.CitationDropNote(n))
	}
	if extraNotes.citeTextDropped > 0 {
		notes = append(notes, codec.CitationCitedTextDropNote(extraNotes.citeTextDropped))
	}
	notes = append(notes, codec.DescribeResponseToolArgsLoss(resp, true)...)
	if resp != nil {
		if resp.Container != nil {
			notes = append(notes, codec.ContainerDropNote())
		}
		if resp.Audio != nil {
			notes = append(notes, codec.AudioOutputDropNote())
		}
		if len(resp.AnthropicDiagnostics) > 0 && string(resp.AnthropicDiagnostics) != "null" {
			notes = append(notes, codec.ResponseAnthropicDiagnosticsDropNote())
		}
		// anthropic 上下文编辑回执同理是 anthropic 专属：本协议响应没有
		// context_management 槽位，索要过上下文裁剪的客户端看不到 applied_edits 明细。
		if len(resp.AnthropicContextManagement) > 0 && string(resp.AnthropicContextManagement) != "null" {
			notes = append(notes, codec.ResponseAnthropicContextManagementDropNote())
		}
	}
	if n := codec.CountResponseContainerUploads(resp); n > 0 {
		notes = append(notes, codec.ContainerUploadDropNote(n))
	}
	if n := codec.CountResponseRedacted(resp); n > 0 {
		notes = append(notes, codec.RedactedDropNote(n))
	}
	notes = append(notes, codec.DescribeResponseTierLoss(resp, Name)...)
	notes = append(notes, codec.DescribeResponseCacheDetailsLoss(resp, Name)...)
	notes = append(notes, codec.DescribeResponseUsageDetailsLoss(resp, Name)...)
	if resp != nil {
		notes = append(notes, codec.DescribeResponseStopReasonLoss(resp.StopReason, Name)...)
		notes = append(notes, codec.DescribeResponseStopSequenceLoss(resp.StopReason, resp.StopSequence, Name)...)
	}
	notes = append(notes, codec.DescribeResponseStopDetailsLoss(resp, Name)...)
	notes = append(notes, codec.DescribeResponseClientMetaLoss(resp, Name)...)
	notes = append(notes, codec.DescribeResponseContentChannelLoss(resp, Name)...)
	notes = append(notes, codec.DescribeResponseToolProvenanceLoss(resp, Name)...)
	// custom 工具调用（responses 自由文本入参）跨族降级：本协议 functionCall.args
	// 是对象槽位，buildResponseBody 以 {"input":…} 投影落进去——入参原文不丢，
	// 丢的是「这是自由文本 custom 调用」的形态。流式 Notes() 已按
	// CustomToolDowngradeNote 报出，非流式此前静默——这里补齐，判据与流式
	// EvBlockStart 的 Kind==ToolCustom 同源、措辞一致（规则 b/c）。chat 非流式
	// 有原生 custom 形态、不降级不报。
	if n := countResponseCustomToolCalls(resp); n > 0 {
		notes = append(notes, codec.CustomToolDowngradeNote(n))
	}
	notes = append(notes, codec.DescribeResponseRefusalLoss(resp, Name)...)
	return body, codec.DedupeNotes(notes), nil
}

// countResponseCustomToolCalls 数出响应里 Kind==ToolCustom 的工具调用块。
// 判据与流式编码器 EvBlockStart 分支（u.Kind == ir.ToolCustom 时
// customToolDowngraded++）同源：自由文本入参经 ObjectInput 投影成
// {"input":…} 落进对象槽，形态降级。空壳（无 ToolUse）不计。
func countResponseCustomToolCalls(resp *ir.Response) int {
	if resp == nil {
		return 0
	}
	n := 0
	for _, b := range resp.Content {
		if b.Type == ir.BlockToolUse && b.ToolUse != nil && b.ToolUse.Kind == ir.ToolCustom {
			n++
		}
	}
	return n
}

type responseBuildInfo struct {
	citationsDropped int
	citeTextDropped  int
}

// encodeFinishReason 把 IR 停因映射到 Gemini finishReason。
// StopToolUse 写 STOP：本族协议工具调用回合也报 STOP，由解码侧按是否出现
// functionCall 重新升格为 tool_use（非流式与流式同一机制）。
func encodeFinishReason(reason ir.StopReason) string {
	switch reason {
	case ir.StopEndTurn, ir.StopToolUse, ir.StopStopSequence, ir.StopCompaction:
		return "STOP"
	case ir.StopMaxTokens, ir.StopContextWindow, ir.StopMaxMessages, ir.StopSteered,
		ir.StopPauseTurn, ir.StopIncomplete:
		// 截断/预算/上下文窗口/通用未完成在 Gemini 只有 MAX_TOKENS 能表达
		// 「输出没正常完」，绝不能折成 STOP 掩盖截断（R8-12）。具体成因
		// 由 DescribeResponseStopReasonLoss 折叠注记报出。
		return "MAX_TOKENS"
	case ir.StopContentFilter:
		return "SAFETY"
	case "":
		return ""
	default:
		return "STOP"
	}
}

// encodeUsageMetadata 是 convertUsage 的逆变换（保留新鲜输入、缓存命中、
// 推理与输出总量的精确往返），不写 *TokensDetails 以免与 UsageDropDims
// 声明的丢弃维不一致。
func encodeUsageMetadata(u ir.Usage, tier string) *wireUsage {
	prompt := u.InputTokens + u.CacheReadTokens + u.CacheWriteTokens
	if prompt < 0 {
		prompt = 0
	}
	out := u.OutputTokens
	if out < 0 {
		out = 0
	}
	thoughts := u.ReasoningTokens
	if thoughts < 0 {
		thoughts = 0
	}
	// 保证 candidatesTokenCount + thoughtsTokenCount == OutputTokens：
	// 异族偶发 ReasoningTokens > OutputTokens 时把 thoughts 钳到 out，
	// 否则旧写法 candOut 归 0 而 thoughts 照写会把输出总量凭空放大。
	if thoughts > out {
		thoughts = out
	}
	candOut := out - thoughts
	cached := u.CacheReadTokens
	if cached < 0 {
		cached = 0
	}
	if prompt == 0 && out == 0 && cached == 0 && tier == "" {
		return nil
	}
	// IR 未单列工具回喂输入槽位：编码回 promptTokenCount（已并入 InputTokens，
	// 并含缓存读写子集）而不写 toolUsePromptTokenCount，totalTokenCount 与 IR 的
	// InputTokens + CacheReadTokens + CacheWriteTokens + OutputTokens 严格相等且往返守恒。
	return &wireUsage{
		PromptTokenCount:     int64(prompt),
		CandidatesTokenCount: int64(candOut),
		CachedContentTokens:  int64(cached),
		ThoughtsTokenCount:   int64(thoughts),
		TotalTokenCount:      int64(prompt + out),
		ServiceTier:          tier,
	}
}

func mappedTierEcho(tier string) string {
	if tier == "" {
		return ""
	}
	mapped, ok := codec.MapServiceTierEcho(tier, Name)
	if !ok {
		return ""
	}
	return mapped
}

// buildResponseBody 把 IR 响应投影成一份 GenerateContentResponse。
// extraNotes 回传编码器实际丢掉但通用 Count* 探测覆盖不到的计数（如无正文可挂的引用），
// 供 EncodeResponseLossy 与流式 Notes() 同口径报出。
func buildResponseBody(resp *ir.Response) ([]byte, responseBuildInfo, error) {
	var info responseBuildInfo
	if resp == nil {
		resp = &ir.Response{}
	}
	var parts []wirePart
	var cites []wireCitationSource
	seenURI := map[string]bool{}
	citeTextByURL := map[string]bool{}
	var unattachedCites int

	for _, b := range resp.Content {
		switch b.Type {
		case ir.BlockText, ir.BlockRefusal:
			if b.Text != "" {
				parts = append(parts, wirePart{Text: b.Text})
			}
		case ir.BlockThinking:
			if b.Thinking == nil || b.Thinking.Redacted {
				continue
			}
			part := wirePart{Text: b.Thinking.Text, Thought: true}
			if _, drop := codec.ForeignEventSignature(b.Thinking.Signature, b.Thinking.SignatureFrom, Name); !drop {
				part.ThoughtSignature = b.Thinking.Signature
			}
			if part.Text == "" && part.ThoughtSignature != "" &&
				mergeSigIntoPrevPart(&parts, part.ThoughtSignature) {
				// 已并回紧邻文本 part 自身的 thoughtSignature，与原 part 形状一致。
			} else if part.Text != "" || part.ThoughtSignature != "" {
				parts = append(parts, part)
			}
		case ir.BlockToolUse:
			if b.ToolUse == nil {
				continue
			}
			args, _ := ir.NormalizeToolInput([]byte(b.ToolUse.ObjectInput()))
			part := wirePart{FunctionCall: &wireFunctionCall{
				Name: b.ToolUse.Name, Args: args, ID: b.ToolUse.ID,
			}}
			if _, drop := codec.ForeignToolSignature(
				b.ToolUse.Signature, b.ToolUse.SignatureFrom, Name, true); !drop {
				part.ThoughtSignature = b.ToolUse.Signature
			}
			parts = append(parts, part)
		case ir.BlockOpaque:
			// 与 Gemini 流式响应编码器及 OpaqueVerbatimFor 契约一致：不透明块
			// 在 Gemini 响应无表达形态且无对应 Count* 注记覆盖，报错而非静默丢块。
			wt, from := "", ""
			if b.Opaque != nil {
				wt, from = b.Opaque.WireType, b.Opaque.From
			}
			return nil, responseBuildInfo{}, fmt.Errorf(
				"cannot encode opaque part %q produced by protocol %q into %s non-stream response: opaque parts are not part of gemini response encoding", wt, from, Name)
		case ir.BlockImage, ir.BlockAudio, ir.BlockDocument, ir.BlockFile,
			ir.BlockServerToolUse, ir.BlockWebSearchToolResult,
			ir.BlockContainerUpload:
			// 响应方向媒体、托管工具与容器引用无 Gemini 客户端可回读的投影形态，
			// 此处跳过，损耗由上方对应 Count* 注记统一报出。
			continue
		}
		for _, c := range b.Citations {
			if !c.Portable() {
				continue
			}
			if c.CitedText != "" {
				citeTextByURL[c.URL] = true
			}
			if !seenURI[c.URL] {
				seenURI[c.URL] = true
				cites = append(cites, wireCitationSource{URI: c.URL, Title: c.Title})
			}
		}
	}

	cand := wireCandidate{Index: 0, FinishReason: encodeFinishReason(resp.StopReason)}
	if len(parts) > 0 {
		cand.Content = &wireContent{Role: roleModel, Parts: parts}
	}
	if len(cites) > 0 {
		hasText := false
		for _, p := range parts {
			if p.Text != "" && !p.Thought {
				hasText = true
				break
			}
		}
		if hasText && cand.Content != nil {
			// 非流式解码器要求候选带正文块（textBlockIdx >= 0）才能把引用挂上。
			cand.CitationMetadata = &wireCitationMetadata{CitationSources: cites}
			// 引用以 uri/title 两维落地，被引原文 cited_text 无处安放而丢失；
			// 只数真正挂上且原本带 cited_text 的来源（整条丢的由 citationsDropped
			// 统一报，避免重复计数）。
			for _, cs := range cites {
				if citeTextByURL[cs.URI] {
					info.citeTextDropped++
				}
			}
		} else {
			unattachedCites = len(cites)
		}
	}
	info.citationsDropped = unattachedCites

	tier := mappedTierEcho(resp.ServiceTier)
	w := wireResponse{
		Candidates:    []wireCandidate{cand},
		UsageMetadata: encodeUsageMetadata(resp.Usage, tier),
		ModelVersion:  resp.Model,
		ResponseID:    resp.ID,
	}
	body, err := json.Marshal(w)
	return body, info, err
}
