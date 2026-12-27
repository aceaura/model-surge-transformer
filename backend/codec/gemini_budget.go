package codec

import (
	"fmt"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// GeminiSupportsThinkingBudget 判定目标 Gemini 模型是否接受 thinkingConfig.thinkingBudget。
// Gemini 4 移除了 thinkingBudget，写入会返回 400，只收 thinkingLevel
// （Bifrost defaultSupportsReasoningBudget / isGemini4Plus，官方 thinking 文档）。
func GeminiSupportsThinkingBudget(model string) bool {
	return !IsGemini4PlusModel(model)
}

// geminiThinkingLevelFromBudget 把 token 预算折算成粗档位（Bifrost
// thinkingLevelFromBudget 固定阈值：<=1024 low、<=8192 medium、其余 high）。
func geminiThinkingLevelFromBudget(budget int) string {
	switch {
	case budget <= 1024:
		return "low"
	case budget <= 8192:
		return "medium"
	default:
		return "high"
	}
}

// GeminiBudgetOnlyThinkingLevel 计算「只收 thinkingLevel 的模型」在 On() 且未走
// GeminiNativeThinkingLevel（即有显式预算或未识别 effort）时该写的 thinkingLevel。
// 返回值空串表示不写 thinkingLevel（如动态预算 -1 留给模型自主决定）。
func GeminiBudgetOnlyThinkingLevel(model string, t *ir.ThinkingConfig) string {
	if t == nil {
		return ""
	}
	if t.BudgetTokens > 0 {
		return GeminiClampThinkingLevel(model, geminiThinkingLevelFromBudget(t.BudgetTokens))
	}
	return ""
}

// shapeGeminiThinkingBudgetGate 记录 Gemini 4+ 预算降级注记（编码分支在
// gemini/encode_request.go 用同一组谓词产出 wire，不修改 Thinking 本身）。
func shapeGeminiThinkingBudgetGate(req *ir.Request, c *noteCollector) {
	t := req.Thinking
	if t == nil || !t.On() || GeminiSupportsThinkingBudget(req.Model) {
		return
	}
	// 无显式预算且能走原生 thinkingLevel 的路径已由 GeminiNativeThinkingLevel 处理。
	if GeminiNativeThinkingLevel(req.Model, t) != "" {
		return
	}
	if t.BudgetTokens > 0 {
		c.replaceLoss("thinking budget", fmt.Sprintf(
			"model %s removed thinkingBudget support (Gemini 4+ rejects thinkingBudget with 400); folded budget %d tokens into the nearest thinkingLevel %q",
			req.Model, t.BudgetTokens, GeminiBudgetOnlyThinkingLevel(req.Model, t)))
		return
	}
	c.rewrite("thinking budget", fmt.Sprintf(
		"model %s rejects thinkingBudget (Gemini 4+); omitted thinkingBudget so the model uses its default dynamic thinking budget instead",
		req.Model))
}
