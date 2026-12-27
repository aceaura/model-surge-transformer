package codec

import (
	"fmt"
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// openAINonReasoningKnown 只匹配官方明确属于非推理系列的 OpenAI 模型名；
// o1/o3/o4、gpt-5/gpt-6、gpt-oss、第三方同名不同质模型与未知路由别名一律 fail-open。
// Thinking.On() 在 gpt-4o 上的保留行为由 R73 锁定，不在本门控范围内。
func openAINonReasoningKnown(model string) bool {
	m := openAIBareModelLower(model)
	switch {
	case strings.HasPrefix(m, "gpt-4o"), strings.HasPrefix(m, "chatgpt-4o"):
		return true
	case strings.HasPrefix(m, "gpt-4.1"):
		return true
	case m == "gpt-4" || strings.HasPrefix(m, "gpt-4-") || strings.HasPrefix(m, "gpt-4-turbo"):
		return true
	case strings.HasPrefix(m, "gpt-3.5"):
		return true
	}
	return false
}

// shapeOpenAINonReasoningOffGate 剥离非推理 OpenAI 模型上必被 400 拒绝的
// 显式关闭态 reasoning 字段与 reasoning.encrypted_content include。
//
// 仅处理 Thinking.Off()：Thinking.On() 在 gpt-4o 等模型上的 fail-open 原样转发
// 由 R73（TestR73EffortLadderSnappingByModel）显式锁定，不在此改动。
func shapeOpenAINonReasoningOffGate(req *ir.Request, c *noteCollector) {
	if !openAINonReasoningKnown(req.Model) {
		return
	}
	if req.Thinking != nil && req.Thinking.Off() {
		// 非推理模型本来就不推理，无需也无法携带 reasoning_effort:"none" / reasoning 对象；
		// 原样发送只换来 unsupported_parameter 400。
		req.Thinking = nil
		c.drop("thinking", fmt.Sprintf(
			"model %s is a non-reasoning OpenAI model and rejects reasoning parameters, omitted disabled-thinking reasoning field so the request is accepted", req.Model))
	}
	if c.name == ProtocolResponses && len(req.Include) > 0 {
		kept := make([]string, 0, len(req.Include))
		dropped := 0
		for _, item := range req.Include {
			if item == "reasoning.encrypted_content" {
				dropped++
				continue
			}
			kept = append(kept, item)
		}
		if dropped > 0 {
			if len(kept) == 0 {
				req.Include = nil
			} else {
				req.Include = kept
			}
			c.drop("include", fmt.Sprintf(
				"model %s is a non-reasoning OpenAI model and rejects reasoning.encrypted_content include (removed reasoning.encrypted_content to avoid upstream 400)", req.Model))
		}
	}
}
