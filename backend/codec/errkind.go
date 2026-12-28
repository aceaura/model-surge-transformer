package codec

import (
	"fmt"
	"html"
	"net/http"
	"strconv"
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/internal/textsafe"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// KindForStatus 按 HTTP 状态码归类错误，并对 400 额外看消息内容：
// 上下文超限与普通参数错误都是 400，但前者不该记作目标的失败。
//
// 四个协议共用这套映射：状态码语义是 HTTP 层的，与协议无关，
// 各协议只在「错误体长什么样」上有差异。
func KindForStatus(status int, message string) ir.ErrorKind {
	switch {
	case status == http.StatusTooManyRequests:
		return ir.ErrRateLimit
	// P1：402 是「当前账号欠费 / 额度耗尽」，换号是唯一正确动作。归 rate_limit 族
	// 让 outcome 从 abnormal（不换号、白烧当前账号直到人工介入）变 retrying（换号重试）。
	case status == http.StatusPaymentRequired:
		return ir.ErrRateLimit
	case status == http.StatusUnauthorized, status == http.StatusForbidden:
		return ir.ErrAuth
	case status == http.StatusNotFound:
		return ir.ErrNotFound
	case status == http.StatusRequestEntityTooLarge:
		return ir.ErrContextExceeded
	// P2：408（请求超时）换目标合理，425（Too Early，TLS 早期数据被拒）极罕见但重试
	// 无害。归 timeout 族让 outcome 从 abnormal 变 retrying；重试次数受 MaxAttempts 兜底。
	case status == http.StatusRequestTimeout, status == http.StatusTooEarly:
		return ir.ErrTimeout
	// 499（Client Closed Request，nginx/gRPC-Gateway 取消请求的惯用状态码）：
	// 归 ErrCanceled 而非默认 ErrInvalidRequest——取消既不该记目标失败，
	// 也不该向客户端渲染成 500 内部错误。
	case status == 499:
		return ir.ErrCanceled
	case status == http.StatusBadRequest:
		if IsContextOverflow(message) {
			return ir.ErrContextExceeded
		}
		return ir.ErrInvalidRequest
	case status >= 500:
		return ir.ErrUpstream
	case status == 0:
		return ir.ErrUpstream
	default:
		return ir.ErrInvalidRequest
	}
}

// contextOverflowMarkers 是各家表达「输入太长」的说法。
// 没有统一错误码，只能匹配消息文本。
var contextOverflowMarkers = []string{
	"context length",
	"context_length",
	"context window",
	"maximum context",
	"too many tokens",
	"prompt is too long",
	"input length",
	"reduce the length",
	"exceeds the maximum",
	// Anthropic 的另一种文案，与 "prompt is too long" 并存。
	"request is too long",
	// Gemini 形态。
	"input token count exceeds",
	"exceeds the context",
	"context limit",
}

// 「token limit」单独出现不算上下文超限：同一措辞也用于速率限制
// （「每分钟 token limit」），误判会把该等待重试的 429 变成不换目标的 400。
// 只有它伴随上下文语境与一个超出类动词才算。做法采自 sub2api 的组合式判定
// （openai_gateway_upstream_errors.go:196-218），它同样不信裸关键词。
var overflowVerbs = []string{"exceed", "too long", "too large"}

func hasOverflowVerb(m string) bool {
	for _, v := range overflowVerbs {
		if strings.Contains(m, v) {
			return true
		}
	}
	return false
}

func IsContextOverflow(message string) bool {
	m := strings.ToLower(message)
	for _, marker := range contextOverflowMarkers {
		if strings.Contains(m, marker) {
			return true
		}
	}
	if strings.Contains(m, "token limit") &&
		strings.Contains(m, "context") && hasOverflowVerb(m) {
		return true
	}
	return false
}

// codeKinds 把各家的错误码/状态串映射到 IR 分类。
//
// 流内错误帧没有 HTTP 状态码，只有这个字符串可依据。不认它就全归 upstream，
// 于是限流会被当成目标故障去累计失败并冷却，而真正该做的是等一等再发。
var codeKinds = map[string]ir.ErrorKind{
	"rate_limit_error":        ir.ErrRateLimit,
	"rate_limit_exceeded":     ir.ErrRateLimit,
	"insufficient_quota":      ir.ErrRateLimit,
	"resource_exhausted":      ir.ErrRateLimit,
	"authentication_error":    ir.ErrAuth,
	"permission_error":        ir.ErrAuth,
	"permission_denied":       ir.ErrAuth,
	"invalid_api_key":         ir.ErrAuth,
	"unauthenticated":         ir.ErrAuth,
	"not_found_error":         ir.ErrNotFound,
	"model_not_found":         ir.ErrNotFound,
	"not_found":               ir.ErrNotFound,
	"invalid_request_error":   ir.ErrInvalidRequest,
	"invalid_argument":        ir.ErrInvalidRequest,
	"context_length_exceeded": ir.ErrContextExceeded,
	// request_too_large 是 Anthropic 官方 413 错误码；conflict_error 对应 409 并发冲突。
	"request_too_large": ir.ErrContextExceeded,
	"conflict_error":    ir.ErrInvalidRequest,
	// P3：风控 / 内容安全拦截码。归 ErrContentFilter（不可重试、outcome=abnormal），
	// 而不是落到 default=ErrUpstream（可重试）：否则调度器会换号重发一个永远被策略
	// 挡下的请求，把整个账号池白烧一遍。码表对齐 sub2api 与旧仓 4b6afce 的 cyber_policy
	// 特例。注意 content_filter 作「错误码」与作「finish_reason / incomplete reason」
	// 是两条不同的路径：后者是正常终止（StopContentFilter），只有错误体里的 code 才走这里。
	"cyber_policy":             ir.ErrContentFilter,
	"content_policy":           ir.ErrContentFilter,
	"content_policy_violation": ir.ErrContentFilter,
	"content_filter":           ir.ErrContentFilter,
	"overloaded_error":         ir.ErrUpstream,
	"api_error":                ir.ErrUpstream,
	// Anthropic 官方 BetaError / ErrorType 闭集成员：流内 error 帧没有 HTTP 状态码，
	// 缺这两条会落 default=ErrUpstream——超时变成上游故障冷却目标，账单额度耗尽
	// 变成不换号的 abnormal。billing_error 与 HTTP 402（StatusPaymentRequired）
	// 同口径归 ErrRateLimit，timeout_error 与 deadline_exceeded/HTTP 408/504 同归 ErrTimeout。
	"timeout_error":     ir.ErrTimeout,
	"billing_error":     ir.ErrRateLimit,
	"unavailable":       ir.ErrUpstream,
	"internal":          ir.ErrUpstream,
	"deadline_exceeded": ir.ErrTimeout,
	"timeout":           ir.ErrTimeout,
	// Codex / OpenAI 细分错误码（codex-rs codex-api error.rs 与 responses_error.rs）：
	// slow_down 与 rate_limit_exceeded 同属可重试限流；spend_limit / credit_balance
	// 与 insufficient_quota 同属额度耗尽（换号而非烧同一把 key）；
	// server_is_overloaded / policy_capacity_unavailable 是容量过载，需退避换连而
	// 不是当 429 扣配额；invalid_prompt 在流内 status=0 时落到 ErrUpstream 会被当成
	// 可重试 500 重发一个永远非法的提示词。
	"slow_down":                         ir.ErrRateLimit,
	"credit_balance_exhausted":          ir.ErrRateLimit,
	"api_key_spend_limit_exceeded":      ir.ErrRateLimit,
	"project_spend_limit_exceeded":      ir.ErrRateLimit,
	"organization_spend_limit_exceeded": ir.ErrRateLimit,
	"invalid_prompt":                    ir.ErrInvalidRequest,
	"server_is_overloaded":              ir.ErrUpstream,
	"policy_capacity_unavailable":       ir.ErrUpstream,
	// 上游取消（Gemini CANCELLED、OpenAI 系 cancelled/canceled）：映射为 ErrCanceled，
	// 让四家流解码器的 emitErrorOnce 落到 TerminalCanceled 而非 TerminalFailed，
	// 避免用户/上游取消被当成目标故障换号重发扣费（R8-07）。
	"cancelled":        ir.ErrCanceled,
	"canceled":         ir.ErrCanceled,
	"context_canceled": ir.ErrCanceled,
}

// KindForCode 按错误码/状态串归类，未知码返回 false 交回调用方。
func KindForCode(code string) (ir.ErrorKind, bool) {
	kind, ok := codeKinds[strings.ToLower(strings.TrimSpace(code))]
	return kind, ok
}

// KindForCodeAndType 按 OpenAI 系「code 表具体条件、type 表责任类别」的语义归类错误：
// code 优先于 type 查 KindForCode（避免 invalid_request_error 的 type 把
// context_length_exceeded 的 code 吞成普通参数错误）；数字 code（如 OpenRouter
// code:429 或字符串 "429"）在 HTTP status 为 0/200（流内帧或无状态网关）时作为
// HTTP 状态码分类并回填到 effStatus。code 未命中且存在真实非 200 HTTP status 时以
// HTTP status 为准，最后才回落 type 与消息文本。返回 (kind, 有效 status)。
func KindForCodeAndType(status int, code, typ, message string) (ir.ErrorKind, int) {
	code = strings.TrimSpace(code)
	typ = strings.TrimSpace(typ)
	effStatus := status
	numericCode := 0
	if n, err := strconv.Atoi(code); err == nil && n >= 400 && n <= 599 {
		numericCode = n
		if status == 0 || status == http.StatusOK {
			effStatus = n
		}
	}
	if kind, ok := KindForCode(code); ok {
		if kind == ir.ErrInvalidRequest && IsContextOverflow(message) {
			return ir.ErrContextExceeded, effStatus
		}
		if (effStatus == 0 || effStatus == http.StatusOK) &&
			(strings.EqualFold(code, "server_is_overloaded") || strings.EqualFold(code, "policy_capacity_unavailable")) {
			// 流内过载错误帧没有 HTTP 状态码：补 529 过载码（而非默认 0→500），
			// 让 Anthropic 出站能渲染 529 overloaded_error，OpenAI 系出站也按 >=500 重试。
			effStatus = 529
		}
		return kind, effStatus
	}
	if numericCode != 0 && (status == 0 || status == http.StatusOK) {
		return KindForStatus(numericCode, message), effStatus
	}
	if status != 0 && status != http.StatusOK {
		return KindForStatus(status, message), effStatus
	}
	if kind, ok := KindForCode(typ); ok {
		if kind == ir.ErrInvalidRequest && IsContextOverflow(message) {
			return ir.ErrContextExceeded, effStatus
		}
		return kind, effStatus
	}
	if IsContextOverflow(message) {
		return ir.ErrContextExceeded, effStatus
	}
	return ir.ErrUpstream, effStatus
}

// KindFor 归类一个上游错误：有真实非 200 HTTP 状态码就以它为准；状态为 0 或
// 200（流内错误帧 / 网关用 HTTP 200 包裹的错误体）时退到体内的错误码、数字
// HTTP 状态码 code（如 OpenRouter 的 429）与消息文本。
//
// 缺了后半段，流内或 HTTP 200 错误体里的限流会被 KindForStatus(0/200) 归成
// upstream 或 invalid_request：调度层据此累计目标失败并冷却，或把 429 渲染成
// 400 交给客户端。与 KindForCodeAndType 的 status 0/200 判据保持一致。
func KindFor(status int, code, message string) ir.ErrorKind {
	if status != 0 && status != http.StatusOK {
		return KindForStatus(status, message)
	}
	if kind, ok := KindForCode(code); ok {
		// 参数错误里混着上下文超限，后者不该记作目标的失败。
		if kind == ir.ErrInvalidRequest && IsContextOverflow(message) {
			return ir.ErrContextExceeded
		}
		return kind
	}
	if n, err := strconv.Atoi(strings.TrimSpace(code)); err == nil && n >= 400 && n <= 599 {
		return KindForStatus(n, message)
	}
	if IsContextOverflow(message) {
		return ir.ErrContextExceeded
	}
	return ir.ErrUpstream
}

// StatusMessage 在错误体无法解析时（网关返回 HTML 之类）给出可读消息，
// 截断以防把整个页面写进日志。
func StatusMessage(status int, body []byte) string {
	const maxLen = 512
	text := strings.TrimSpace(string(body))
	if text == "" {
		return fmt.Sprintf("upstream returned %d", status)
	}
	// HTML 错误页（Cloudflare / 反代 502、413 等）：标签原文塞进 message 既难读，
	// 又可能污染下游按关键词做的上下文超限判定。改取 <title> 摘要，无标题给纯状态文案。
	if looksLikeHTML(text) {
		if title := htmlTitleText(text); title != "" {
			return fmt.Sprintf("upstream returned %d: %s", status,
				textsafe.Truncate(title, maxLen))
		}
		return fmt.Sprintf("upstream returned %d", status)
	}
	return fmt.Sprintf("upstream returned %d: %s", status,
		textsafe.Truncate(text, maxLen))
}

// looksLikeHTML 判断一段文本是否是 HTML 文档片段而非普通文本或 JSON。
func looksLikeHTML(s string) bool {
	t := strings.ToLower(strings.TrimSpace(s))
	if strings.HasPrefix(t, "<!doctype html") || strings.HasPrefix(t, "<html") {
		return true
	}
	// 允许前面带 XML 声明、注释或少量空白后紧跟 <head>/<title>/<body>。
	return strings.HasPrefix(t, "<") && (strings.Contains(t, "</html>") ||
		strings.HasPrefix(t, "<head") || strings.HasPrefix(t, "<title") ||
		strings.HasPrefix(t, "<body"))
}

// htmlTitleText 提取 <title> 纯文本并解常见 HTML 实体；无标题返回空串。
func htmlTitleText(s string) string {
	lower := strings.ToLower(s)
	start := strings.Index(lower, "<title")
	if start < 0 {
		return ""
	}
	gt := strings.IndexByte(lower[start:], '>')
	if gt < 0 {
		return ""
	}
	contentStart := start + gt + 1
	endRel := strings.Index(lower[contentStart:], "</title>")
	if endRel < 0 {
		return ""
	}
	inner := strings.TrimSpace(stripAngleTags(s[contentStart : contentStart+endRel]))
	return strings.Join(strings.Fields(html.UnescapeString(inner)), " ")
}

func stripAngleTags(s string) string {
	var b strings.Builder
	inTag := false
	for _, r := range s {
		switch r {
		case '<':
			inTag = true
		case '>':
			inTag = false
		default:
			if !inTag {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

// StatusForKind 是 KindForStatus 的反向映射，供入站 codec 决定响应状态码。
func StatusForKind(kind ir.ErrorKind) int {
	switch kind {
	case ir.ErrInvalidRequest, ir.ErrContextExceeded, ir.ErrContentFilter:
		return http.StatusBadRequest
	case ir.ErrAuth:
		return http.StatusUnauthorized
	case ir.ErrNotFound:
		return http.StatusNotFound
	case ir.ErrRateLimit:
		return http.StatusTooManyRequests
	case ir.ErrTimeout:
		return http.StatusGatewayTimeout
	case ir.ErrTransport:
		// 502 而不是 ErrUpstream 的 500：500 是「上游出错了」，
		// 502 是「没连上上游」，客户端据此能分清要不要重发。
		return http.StatusBadGateway
	case ir.ErrCanceled:
		// 499 属于 4xx 类，官方 google-genai / anthropic / openai SDK 均按
		// 客户端错误解析（不进 5xx ServerError/InternalServerError 分支）。
		return 499
	default:
		return http.StatusInternalServerError
	}
}
