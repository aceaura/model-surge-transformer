package responses

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// compactionCheckpointSummary 从可解的 compaction 检查点中取出明文摘要。
// 支持两类网关自产的可移植格式：
//   - uni-api: "compact-v1:" + URL_SAFE_NO_PAD base64(UTF-8 摘要)
//   - LiteLLM: encrypted_content 为 JSON {"type":"compaction","content":"..."}（或 summary 字段）
//
// OpenAI 官方原生 encrypted_content（gAAAA... Fernet 密文）返回 ("", false)，
// 交由 BlockOpaque 走同族逐字路径，绝不把密文字节当文本塞进消息。
func compactionCheckpointSummary(item wireItem) (string, bool) {
	enc := strings.TrimSpace(item.EncryptedContent)
	const prefix = "compact-v1:"
	if strings.HasPrefix(enc, prefix) {
		raw := strings.TrimPrefix(enc, prefix)
		if raw == "" || len(raw) > 64*1024 {
			return "", false
		}
		b, err := base64.RawURLEncoding.DecodeString(raw)
		if err != nil {
			b, err = base64.URLEncoding.DecodeString(raw)
		}
		if err != nil || !utf8.Valid(b) {
			return "", false
		}
		s := strings.TrimSpace(string(b))
		if s == "" {
			return "", false
		}
		return s, true
	}
	if strings.HasPrefix(enc, "{") {
		var obj struct {
			Type    string `json:"type"`
			Content string `json:"content"`
			Summary string `json:"summary"`
		}
		if err := json.Unmarshal([]byte(enc), &obj); err == nil && obj.Type == "compaction" {
			s := strings.TrimSpace(obj.Content)
			if s == "" {
				s = strings.TrimSpace(obj.Summary)
			}
			if s != "" {
				return s, true
			}
		}
	}
	return "", false
}
