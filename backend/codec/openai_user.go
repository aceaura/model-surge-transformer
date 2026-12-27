package codec

import (
	"fmt"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// OpenAIMaxUserFieldLength 镜像 Bifrost core/providers/openai/utils.go 的
// MaxUserFieldLength = 64：OpenAI Chat Completions 与 Responses 拒绝长度超过
// 64 的 user 字段（400），Bifrost SanitizeUserField 超限直接置 nil 省略。
const OpenAIMaxUserFieldLength = 64

// SanitizeOpenAIUserField 镜像 Bifrost SanitizeUserField：超过 64 字节返回空串
// （出站 omitempty 省略），不截断成前缀以免把哈希/追踪 id 改成指向另一个端用户的
// 错误身份。
func SanitizeOpenAIUserField(s string) string {
	if len(s) > OpenAIMaxUserFieldLength {
		return ""
	}
	return s
}

// shapeOpenAIUserFieldBound 在整形阶段对超长 user 字段报丢弃注记；不删改
// req.Metadata["user_id"] 原值，编码器直接调用 SanitizeOpenAIUserField 保证
// EncodeRequest 与 EncodeRequestLossy 出站字节一致。
func shapeOpenAIUserFieldBound(req *ir.Request, c *noteCollector) {
	if id := req.Metadata["user_id"]; len(id) > OpenAIMaxUserFieldLength {
		c.drop("user", fmt.Sprintf("OpenAI rejects a user identifier longer than %d, omitted the oversized user field instead of failing with 400", OpenAIMaxUserFieldLength))
	}
}
