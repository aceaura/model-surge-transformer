package codec

import (
	"regexp"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// Anthropic metadata.user_id 只收外部不透明标识（UUID、哈希等），官方
// MetadataParam 明确「Do not include any identifying information such as
// name, email address, or phone number」，上游会拒绝邮箱形态的 user_id。
// 镜像 LiteLLM llms/anthropic/chat/transformation.py 的 _valid_user_id 判据
// （其 map_openai_params 注释原文 "anthropic fails on emails"）。
var (
	anthropicUserIDEmailRe = regexp.MustCompile(`^[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}$`)
	anthropicUserIDPhoneRe = regexp.MustCompile(`^\+?[\d\s()-]{7,}$`)
)

// SanitizeAnthropicUserID 镜像 LiteLLM _valid_user_id：命中邮箱或电话模式时
// 返回空串（出站 omitempty 省略），不截断改写——改写后的假 id 会让上游按
// 错误身份做滥用归因，不如干脆不带。空串原样返回。
func SanitizeAnthropicUserID(s string) string {
	if s == "" {
		return ""
	}
	if anthropicUserIDEmailRe.MatchString(s) || anthropicUserIDPhoneRe.MatchString(s) {
		return ""
	}
	return s
}

// shapeAnthropicUserID 在整形阶段为会被编码器省略的端用户标识补有损注记；
// 不改动 req 原值，编码器调用 SanitizeAnthropicUserID 保证
// EncodeRequest 与 EncodeRequestLossy 出站字节完全一致。
func shapeAnthropicUserID(req *ir.Request, c *noteCollector) {
	rawUID := req.Metadata["user_id"]
	wireID := SanitizeAnthropicUserID(rawUID)
	if rawUID != "" && wireID == "" {
		c.drop("metadata.user_id",
			"identifier looks like an email address or phone number: Anthropic metadata.user_id accepts only opaque identifiers and rejects PII-shaped values")
	}
	// 编码器在 metadata.user_id 槽空出（原本为空或刚被消毒省略）时会把
	// safety_identifier 折进同一槽位；它若同样是 PII 形态，也会一并被省略。
	if wireID == "" && req.SafetyIdentifier != "" && SanitizeAnthropicUserID(req.SafetyIdentifier) == "" {
		c.drop("safety_identifier",
			"identifier looks like an email address or phone number: Anthropic metadata.user_id accepts only opaque identifiers")
	}
}
