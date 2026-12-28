package codec

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/aceaura/model-surge-transformer/backend/codec/ratelimit"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// messageFields 是各家放错误消息的字段名，按可信度排序。
//
// 只有 message 是三大协议共同的规范字段，其余都是网关与兼容层的自创写法。
// 转发链上每多一跳就可能换一种，靠猜不如把见过的都列出来：提不出消息就只能
// 把整段 body 塞给运维，那等于没归一化。
var messageFields = []string{
	"message",
	"msg",
	"error_msg",
	"errorMessage",
	"detail",
	"description",
	"err",
	"reason",
}

// ExtractMessage 从任意形状的上游错误体里挖出人能读的消息。
//
// 逐级下钻 error / response.error 这类包装层，再按 messageFields 的顺序取值。
// 提不到返回空串，由调用方回落到状态码描述——宁可给一句「upstream returned
// 503」，也不能产出一个消息为空的错误对象：那在流水里查不出任何东西。
func ExtractMessage(body []byte) string {
	var v any
	if json.Unmarshal(body, &v) != nil {
		return ""
	}
	return messageFrom(v, 0)
}

// RefineMessage 修一条已经从规范字段取到的消息。
//
// 上游常把下游的整个错误体字符串化塞进 message，此时里面才是真消息。
// 不是 JSON 就原样返回。
func RefineMessage(message string) string {
	if inner := unwrapJSONString(message, 0); inner != "" {
		// 代理常把下游整张 HTML 错误页字符串化塞进 JSON 的 message 字段。
		if looksLikeHTML(inner) {
			if title := htmlTitleText(inner); title != "" {
				return title
			}
			return "upstream returned an HTML error page"
		}
		return inner
	}
	trimmed := strings.TrimSpace(message)
	if looksLikeHTML(trimmed) {
		if title := htmlTitleText(trimmed); title != "" {
			return title
		}
		return "upstream returned an HTML error page"
	}
	return trimmed
}

// FallbackError 在协议自家的错误结构解析不出消息时兜底。
//
// 先尽力从任意形状里挖消息，挖不到才回落到状态码描述——绝不产出消息为空的
// 错误对象，那在流水里查不出任何东西。
func FallbackError(status int, body []byte) *ir.Error {
	message := ExtractMessage(body)
	var raw string
	if message == "" {
		message = StatusMessage(status, body)
		if len(strings.TrimSpace(string(body))) > 0 {
			raw = string(body)
		}
	}
	code := ExtractCode(body)
	err := ir.NewError(KindFor(status, code, message), status, code, message)
	err.RawBody = raw
	return err
}

// ExtractCode 从错误体里尽力提取错误码（error.code 优先，其次顶层 code）。
// 兼容字符串码（"rate_limit_exceeded"）与数字码（OpenRouter 的 429、OpenAI 网关的
// 数字 code）：数字按原样转为字符串交回 KindFor 归类。布尔/null/对象/数组不算 code。
func ExtractCode(body []byte) string {
	var top map[string]json.RawMessage
	if json.Unmarshal(body, &top) != nil || top == nil {
		return ""
	}
	if raw, ok := top["error"]; ok && len(raw) > 0 && raw[0] == '{' {
		var inner map[string]json.RawMessage
		if json.Unmarshal(raw, &inner) == nil {
			if code := rawCodeText(inner["code"]); code != "" {
				return code
			}
		}
	}
	return rawCodeText(top["code"])
}

func rawCodeText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return ""
		}
		return strings.TrimSpace(s)
	}
	if (raw[0] >= '0' && raw[0] <= '9') || raw[0] == '-' {
		var n json.Number
		if json.Unmarshal(raw, &n) == nil {
			return n.String()
		}
	}
	return ""
}

// SalvagedError 是消息解不出、但同一 error 对象的其余字段解出来了的出口。
//
// 典型形态是代理把 message 写成数字：外层 body 已是合法 JSON，内层只可能
// 类型不匹配，而 Go 的解码器记下类型错误后仍会把其余键解完——code 其实
// 已经拿到了。拿 err != nil 当「什么都没解到」会把上游自报的错误码一并
// 丢掉：归因靠的是 code，回落原文只负责让失败可见，替代不了归因。
//
// 消息按 ExtractMessage → 状态码描述回落，与 FallbackError 同口径；
// 分类走 KindFor，与各协议 convertError 同判据：真实非 200 HTTP status 与
// KindForStatus 等价，status 为 0/200（流内帧或无状态码网关）时按 code 归类。
func SalvagedError(status int, body []byte, code string) *ir.Error {
	message := ExtractMessage(body)
	var raw string
	if message == "" {
		message = StatusMessage(status, body)
		if len(strings.TrimSpace(string(body))) > 0 {
			raw = string(body)
		}
	}
	err := ir.NewError(KindFor(status, code, message), status, code, message)
	err.RawBody = raw
	return err
}

// WithParam 给已归一的错误补上出问题的字段名，已有值时不覆盖。
//
// 放在 DecodeError 的出口统一调用，而不是各协议自己从 wire 结构里取：
// 只有 openai 系两个协议的 wireError 有 param 位，另两个没有，而错误体常来自
// 兼容层代理——anthropic 端点回一个 openai 形状的错误体是常态。从原始字节挖
// 能同时覆盖结构化路径与 FallbackError 路径。
func WithParam(err *ir.Error, body []byte) *ir.Error {
	if err == nil || err.Param != "" {
		return err
	}
	err.Param = ExtractParam(body)
	return err
}

// WithRetryAfter 给已归一的错误补上上游明示的最早可重试时刻。
//
// 与 WithParam 一样放在 DecodeError 的出口统一调用：限流重试提示是跨协议的，
// 每个协议都可能收到，让各协议自己解会解出四套判据。来源有三处：响应头
// （ratelimit.ResetAt）、错误消息里的 "try again in Xs" 文案（ratelimit.FromMessage，
// 采自 Codex 对限流/过载错误的解析规则，h 为 nil 的流内错误帧同样适用），以及
// 错误上已有的值（如 Gemini 的 RetryInfo）。
//
// 多个来源同时存在时**取更早的那个**，与 ratelimit.ResetAt 跨多个头取最早同口径。
//
// 都没有可信值时保持原状——绝不编造，编造会把可用目标锁住。
func WithRetryAfter(err *ir.Error, h http.Header) *ir.Error {
	if err == nil {
		return err
	}
	now := time.Now()
	earliest := ratelimit.ResetAt(h, now)
	// 只对可重试族采信消息里的等待提示：参数错误里引用一句 "try again in ..."
	// 也不该被当成调度依据。
	switch err.Kind {
	case ir.ErrRateLimit, ir.ErrUpstream, ir.ErrTimeout:
		fromMsg := ratelimit.FromMessage(err.Message, now)
		if !fromMsg.IsZero() && (earliest.IsZero() || fromMsg.Before(earliest)) {
			earliest = fromMsg
		}
	}
	if earliest.IsZero() {
		return err
	}
	if err.RetryAfter.IsZero() || earliest.Before(err.RetryAfter) {
		err.RetryAfter = earliest
	}
	return err
}

// ExtractParam 从上游错误体里取出出问题的请求字段名。
//
// 只认 error.param 与顶层 param 两种位置，与 ExtractMessage 的宽松策略刻意相反：
// message 认错了只是文案不准，param 认错了会把客户端引向一个根本没问题的字段，
// 让它照着改——那比不给这个字段更糟。
func ExtractParam(body []byte) string {
	var v map[string]any
	if json.Unmarshal(body, &v) != nil {
		return ""
	}
	if inner, ok := v["error"].(map[string]any); ok {
		if s, ok := inner["param"].(string); ok {
			return strings.TrimSpace(s)
		}
	}
	if s, ok := v["param"].(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

// maxUnwrapDepth 限制下钻层数：错误体来自外部，深层嵌套可能是恶意构造，
// 也可能只是层层转发的产物，两种情况都没有再往下找的价值。
const maxUnwrapDepth = 6

func messageFrom(v any, depth int) string {
	if depth > maxUnwrapDepth {
		return ""
	}
	switch t := v.(type) {
	case string:
		// 消息位上放着一段完整 JSON：上游把下游的错误体整个字符串化塞了进来。
		// 直接回显会让运维读到一堆转义引号，真正的消息还在里面。
		if inner := unwrapJSONString(t, depth); inner != "" {
			return inner
		}
		return strings.TrimSpace(t)
	case map[string]any:
		for _, key := range messageFields {
			if got := messageFrom(t[key], depth+1); got != "" {
				return got
			}
		}
		// 包装层本身不带消息，往下一层找。
		for _, key := range []string{"error", "response", "data", "body", "details", "errors"} {
			if got := messageFrom(t[key], depth+1); got != "" {
				return got
			}
		}
	case []any:
		// gemini 的 details 是数组，火山的部分网关也会返回错误列表。
		for _, item := range t {
			if got := messageFrom(item, depth+1); got != "" {
				return got
			}
		}
	}
	return ""
}

// unwrapJSONString 在字符串本身是 JSON 对象/数组时二次解包。
func unwrapJSONString(s string, depth int) string {
	trimmed := strings.TrimSpace(s)
	if !strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[") {
		return ""
	}
	var inner any
	if json.Unmarshal([]byte(trimmed), &inner) != nil {
		return ""
	}
	return messageFrom(inner, depth+1)
}

// NormalizeStreamErrorJSON 只处理「json.Valid 为真但 wire struct 因字符串字段类型不符而解不开」的
// 错误信封：把指定字符串字段的非字符串标量转写成 JSON 字符串（保留原始字面量，如 429 -> "429"），
// 可选地把字符串形态的 error 包装成 {type:"api_error",message:...}。不解析/改写业务内容字段。
func NormalizeStreamErrorJSON(data []byte, topFields, errFields []string, wrapStringErr bool) ([]byte, bool) {
	var m map[string]json.RawMessage
	if json.Unmarshal(data, &m) != nil {
		return nil, false
	}
	coerce := func(mm map[string]json.RawMessage, keys []string) {
		for _, k := range keys {
			v, ok := mm[k]
			if !ok {
				continue
			}
			t := bytes.TrimSpace(v)
			if len(t) == 0 || t[0] == '"' || bytes.Equal(t, []byte("null")) {
				continue
			}
			if b, err := json.Marshal(string(t)); err == nil {
				mm[k] = b
			}
		}
	}
	coerce(m, topFields)
	if rawErr, ok := m["error"]; ok {
		t := bytes.TrimSpace(rawErr)
		if wrapStringErr && len(t) > 0 && t[0] == '"' {
			var s string
			if json.Unmarshal(rawErr, &s) == nil {
				if b, err := json.Marshal(map[string]string{"type": "api_error", "message": s}); err == nil {
					m["error"] = b
				}
			}
		} else if len(t) > 0 && t[0] == '{' && len(errFields) > 0 {
			var em map[string]json.RawMessage
			if json.Unmarshal(rawErr, &em) == nil {
				coerce(em, errFields)
				if b, err := json.Marshal(em); err == nil {
					m["error"] = b
				}
			}
		}
	}
	// 兼容 Responses response.failed / response.completed 内嵌 response.error.message 为数字的情形。
	if rawResp, ok := m["response"]; ok && len(errFields) > 0 {
		var rm map[string]json.RawMessage
		if json.Unmarshal(rawResp, &rm) == nil {
			if inner, ok := rm["error"]; ok && len(bytes.TrimSpace(inner)) > 0 && bytes.TrimSpace(inner)[0] == '{' {
				var im map[string]json.RawMessage
				if json.Unmarshal(inner, &im) == nil {
					coerce(im, errFields)
					if b, err := json.Marshal(im); err == nil {
						rm["error"] = b
					}
				}
				if b, err := json.Marshal(rm); err == nil {
					m["response"] = b
				}
			}
		}
	}
	out, err := json.Marshal(m)
	return out, err == nil
}
