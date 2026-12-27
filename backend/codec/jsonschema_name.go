package codec

import "strings"

// DefaultOpenAIJSONSchemaName 是 OpenAI Structured Outputs 在调用方未提供
// name 时的补位名（LiteLLM 同口径："response_schema"）。
const DefaultOpenAIJSONSchemaName = "response_schema"

// openAIJSONSchemaNameMaxLen 是官方 SDK 注释与上游服务端对 json_schema.name
// 的长度上限（64 个字符）。
const openAIJSONSchemaNameMaxLen = 64

// SanitizeOpenAIJSONSchemaName 把 OpenAI json_schema.name 收敛到官方契约
// ^[A-Za-z0-9_-]{1,64}$：
//   - Chat Completions：response_format.json_schema.name（Required[str]）；
//   - Responses：text.format.name（ResponseFormatTextJSONSchemaConfigParam）。
//
// 非白名单字符（点、空格、中文等）替换为下划线，超 64 字符截断，空名补默认名。
// Anthropic output_config.format 与 Gemini responseSchema 入站不带 schema 名，
// 跨族到 OpenAI 若不补名会被 omitempty 抹掉触发 400。返回 (清洗后名字, 是否改动)。
func SanitizeOpenAIJSONSchemaName(raw string) (string, bool) {
	if strings.TrimSpace(raw) == "" {
		return DefaultOpenAIJSONSchemaName, raw != DefaultOpenAIJSONSchemaName
	}
	if isValidOpenAIJSONSchemaName(raw) {
		return raw, false
	}
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	s := b.String()
	if len(s) > openAIJSONSchemaNameMaxLen {
		s = s[:openAIJSONSchemaNameMaxLen]
	}
	if s == "" {
		s = DefaultOpenAIJSONSchemaName
	}
	return s, s != raw
}

func isValidOpenAIJSONSchemaName(s string) bool {
	if len(s) == 0 || len(s) > openAIJSONSchemaNameMaxLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			continue
		}
		return false
	}
	return true
}
