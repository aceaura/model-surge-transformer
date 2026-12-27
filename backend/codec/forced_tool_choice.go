package codec

import (
	"fmt"
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// ModelRejectsForcedToolChoice 镜像 Bifrost DefaultSupportsForcedToolChoice 的
// 模型名回退（取反）：Fable 5.1 / Mythos 5.1 与 Opus 5.5 上游会直接 400 拒绝
// 强制工具选择（Anthropic 的 "any"/"tool"，OpenAI 的 "required"/指定函数），
// 但允许 auto / none。模型名无法识别时 fail-open 返回 false。
func ModelRejectsForcedToolChoice(model string) bool {
	m := strings.ToLower(model)
	isFable51 := (strings.Contains(m, "fable") || strings.Contains(m, "mythos")) &&
		(strings.Contains(m, "5-1") || strings.Contains(m, "5.1"))
	isOpus55 := strings.Contains(m, "opus") &&
		(strings.Contains(m, "5-5") || strings.Contains(m, "5.5"))
	return isFable51 || isOpus55
}

// GateForcedToolChoice 在目标模型拒收强制 tool_choice 且调用方给了强制模式
// （ToolChoiceAny / ToolChoiceTool）时返回 nil（让出站省略 tool_choice 键，
// 由上游回落到默认 auto），其余情况原样返回 tc。不修改入参指向的结构。
func GateForcedToolChoice(tc *ir.ToolChoice, model string) *ir.ToolChoice {
	if tc == nil || !ModelRejectsForcedToolChoice(model) {
		return tc
	}
	if tc.Mode == ir.ToolChoiceAny || tc.Mode == ir.ToolChoiceTool {
		return nil
	}
	return tc
}

// shapeUnsupportedForcedToolChoice 在整形阶段应用同一模型门控。
// 必须在 shapeParams 之前执行：否则 shapeParams 会因 thinking 与强制工具互斥
// 先关掉 thinking（而 Fable/Mythos 与 Opus 5.5 恒拒 disabled thinking），
// 正确做法是省略被拒的强制 tool_choice、保留模型默认思考。
func shapeUnsupportedForcedToolChoice(req *ir.Request, c *noteCollector) {
	if req.ToolChoice == nil {
		return
	}
	if GateForcedToolChoice(req.ToolChoice, req.Model) != nil {
		return
	}
	req.ToolChoice = nil
	c.drop("tool_choice", fmt.Sprintf("model %s rejects forced tool_choice any/tool with 400, omitted tool_choice so the request runs under the default auto tool choice instead", req.Model))
}
