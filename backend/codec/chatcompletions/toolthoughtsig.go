package chatcompletions

import (
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/codec"
)

// thoughtSigSeparator 是 LiteLLM 把 thoughtSignature 编进 tool_calls[].id 的分隔符
// （形态为 call_<id>__thought__<base64>）。Gemini 原生 functionCall.id 不得带此后缀。
const thoughtSigSeparator = "__thought__"

// maxToolThoughtSigLen 限制签名 base64 文本上限（16KB），避免把超长任意串误当签名。
const maxToolThoughtSigLen = 16384

// splitThoughtID 按第一个 __thought__ 切分工具调用 id：返回干净 id 与后缀候选。
// 只要出现分隔符，后缀段一律从对外 id 剥离（无论后缀是不是合法 base64），
// 与 LiteLLM tool_call_id.split("__thought__", 1)[0] 行为对齐。
func splitThoughtID(id string) (cleanID, suffix string) {
	clean, tail, ok := strings.Cut(id, thoughtSigSeparator)
	if !ok {
		return id, ""
	}
	return clean, tail
}

func cleanThoughtCallID(id string) string {
	clean, _ := splitThoughtID(id)
	return clean
}

// validGeminiToolSignature 校验候选串确实是可回给 Gemini 的 base64 签名：
// 严格 base64（拒绝空白/换行/非字母表字符）、非超长、且不带 OpenAI gAAAA 等
// 别家密文前缀（复用 codec.ForeignToolSignature 同一判据，防把别家密文标成 Gemini）。
func validGeminiToolSignature(sig string) bool {
	// StdEncoding.DecodeString 会静默忽略 \r/\n，须显式拒绝以符合
	// Python base64.b64decode(validate=True) 的严格语义。
	if sig == "" || len(sig) > maxToolThoughtSigLen || strings.ContainsAny(sig, "\r\n\t ") {
		return false
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(sig)
	if err != nil || len(raw) == 0 {
		if raw, err = base64.RawStdEncoding.Strict().DecodeString(sig); err != nil || len(raw) == 0 {
			return false
		}
	}
	_, drop := codec.ForeignToolSignature(sig, codec.ProtocolGemini, codec.ProtocolGemini, true)
	return !drop
}

func thoughtSignatureField(m map[string]json.RawMessage) string {
	if len(m) == 0 {
		return ""
	}
	raw, ok := m["thought_signature"]
	if !ok {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return ""
	}
	return s
}

// explicitToolThoughtSignature 只查显式字段载体（流式分片累积用，不切分可能尚未到齐的 id）：
// ① extra_content.google → ② extra_content.vertex（Google 官方 OpenAI 兼容层）
// → ③ 顶层 provider_specific_fields → ④ function.provider_specific_fields（LiteLLM）。
// 按序取第一个通过严格校验的候选。
func explicitToolThoughtSignature(tc wireToolCall) string {
	var candidates []string
	if tc.ExtraContent != nil {
		if tc.ExtraContent.Google != nil {
			candidates = append(candidates, tc.ExtraContent.Google.ThoughtSignature)
		}
		if tc.ExtraContent.Vertex != nil {
			candidates = append(candidates, tc.ExtraContent.Vertex.ThoughtSignature)
		}
	}
	candidates = append(candidates,
		thoughtSignatureField(tc.ProviderSpecificFields),
		thoughtSignatureField(tc.Function.ProviderSpecificFields),
	)
	for _, c := range candidates {
		if validGeminiToolSignature(c) {
			return c
		}
	}
	return ""
}

// extractToolThoughtSignature 从非流式工具调用提取签名与干净调用 id：
// 显式载体优先于 id 的 __thought__ 后缀；签名来源统一标 ProtocolGemini，
// 使其经 IR 桥接到 Gemini 出站时能挂回对应 functionCall part 的 thoughtSignature。
func extractToolThoughtSignature(tc wireToolCall) (sig, cleanID string) {
	cleanID, idSuffix := splitThoughtID(tc.ID)
	if s := explicitToolThoughtSignature(tc); s != "" {
		return s, cleanID
	}
	if validGeminiToolSignature(idSuffix) {
		return idSuffix, cleanID
	}
	return "", cleanID
}
