package codec

import (
	"fmt"
	"sort"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// OpenAIMaxUserFieldLength 镜像 Bifrost core/providers/openai/utils.go 的
// MaxUserFieldLength = 64：OpenAI Chat Completions 与 Responses 拒绝长度超过
// 64 的 user 字段（400），Bifrost SanitizeUserField 超限直接置 nil 省略。
const OpenAIMaxUserFieldLength = 64

// OpenAIMaxSafetyIdentifierLength 是 OpenAI 官方 safety_identifier 的长度上限
// （openai Python SDK chat/completion_create_params.py 与 responses/response_create_params.py
// docstring 均为 maximum length of 128 characters，超限上游返回 400）。与 user 同款
// 按字节长度保守判定，不截断改写用户标识。
const OpenAIMaxSafetyIdentifierLength = 128

// OpenAI Chat Completions 与 Responses 的 metadata 官方上限：至多 16 对，
// 键长 1..64、值长不超过 512（OpenAI Python SDK chat/completion_create_params.go
// 与 responses/response_create_params.go metadata docstring）。超限上游返回 400。
const (
	OpenAIMaxMetadataEntries     = 16
	OpenAIMaxMetadataKeyLength   = 64
	OpenAIMaxMetadataValueLength = 512
)

// SanitizeOpenAIMetadata 丢弃非法键（空或超 64 字节）与超 512 字节的值，再按
// 键排序确定性截取前 16 对。不改动入参 map；全被丢弃或入参为空时返回 nil 走
// omitempty 省略。编码器直接调用以保证 EncodeRequest 与 EncodeRequestLossy
// 出站字节一致，整形注记经同一函数判断丢弃条数。
func SanitizeOpenAIMetadata(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k, v := range m {
		if len(k) == 0 || len(k) > OpenAIMaxMetadataKeyLength || len(v) > OpenAIMaxMetadataValueLength {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) > OpenAIMaxMetadataEntries {
		keys = keys[:OpenAIMaxMetadataEntries]
	}
	if len(keys) == 0 {
		return nil
	}
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		out[k] = m[k]
	}
	return out
}

func shapeOpenAIMetadataBound(req *ir.Request, c *noteCollector) {
	if len(req.ClientMetadata) == 0 {
		return
	}
	if kept := len(SanitizeOpenAIMetadata(req.ClientMetadata)); kept != len(req.ClientMetadata) {
		c.drop("metadata", fmt.Sprintf("OpenAI accepts at most %d metadata pairs with keys of 1-%d characters and values up to %d characters; omitted %d invalid or excess pair(s)",
			OpenAIMaxMetadataEntries, OpenAIMaxMetadataKeyLength, OpenAIMaxMetadataValueLength, len(req.ClientMetadata)-kept))
	}
}

// SanitizeOpenAIUserField 镜像 Bifrost SanitizeUserField：超过 64 字节返回空串
// （出站 omitempty 省略），不截断成前缀以免把哈希/追踪 id 改成指向另一个端用户的
// 错误身份。
func SanitizeOpenAIUserField(s string) string {
	if len(s) > OpenAIMaxUserFieldLength {
		return ""
	}
	return s
}

// SanitizeOpenAISafetyIdentifier 与 SanitizeOpenAIUserField 同口径：超过 128 字节返回
// 空串（出站 omitempty 省略）而不是截断成另一个端用户的前缀身份，也不回显标识值。
func SanitizeOpenAISafetyIdentifier(s string) string {
	if len(s) > OpenAIMaxSafetyIdentifierLength {
		return ""
	}
	return s
}

// shapeOpenAIUserFieldBound 在整形阶段对超长 user / safety_identifier 字段报丢弃注记；
// 不删改 req.Metadata["user_id"] 与 req.SafetyIdentifier 原值，编码器直接调用
// SanitizeOpenAIUserField / SanitizeOpenAISafetyIdentifier 保证 EncodeRequest 与
// EncodeRequestLossy 出站字节一致。注记只提长度上限，不回显标识值。
func shapeOpenAIUserFieldBound(req *ir.Request, c *noteCollector) {
	if id := req.Metadata["user_id"]; len(id) > OpenAIMaxUserFieldLength {
		c.drop("user", fmt.Sprintf("OpenAI rejects a user identifier longer than %d, omitted the oversized user field instead of failing with 400", OpenAIMaxUserFieldLength))
	}
	if len(req.SafetyIdentifier) > OpenAIMaxSafetyIdentifierLength {
		c.drop("safety_identifier", fmt.Sprintf("OpenAI rejects a safety_identifier longer than %d characters, omitted the oversized safety_identifier instead of failing with 400", OpenAIMaxSafetyIdentifierLength))
	}
}
