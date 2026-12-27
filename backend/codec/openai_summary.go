package codec

import (
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// ResolveOpenAIReasoningSummary 镜像 Bifrost openai/responses.go 对
// reasoning.summary == "none" 的处理：summary:"none" 是 Anthropic 专属取值
// （对应 display:"omitted"），OpenAI Responses 只接受 auto / concise / detailed，
// 传 "none" 会 400。返回 "" 交给既有空值分支（开启思考时回落默认 auto；
// 未表态开关且无其他子参数时省略整个 reasoning 对象）。
func ResolveOpenAIReasoningSummary(summary string) string {
	if summary == "none" {
		return ""
	}
	return summary
}

// shapeOpenAIReasoningSummary 在整形阶段清掉 thinking.Summary 里的 "none"
// 并留有损注记（客户端不想要摘要正文，但上游只会按 auto 给摘要，偏好本身丢失）。
func shapeOpenAIReasoningSummary(req *ir.Request, c *noteCollector) {
	t := req.Thinking
	if t == nil || t.Off() || t.Summary != "none" {
		return
	}
	tc := *t
	tc.Summary = ""
	req.Thinking = &tc
	c.drop("reasoning.summary", "OpenAI reasoning.summary only accepts auto/concise/detailed and rejects Anthropic-specific none with 400, omitted summary so the request falls back to default auto summaries instead")
}
