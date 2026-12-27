package codec

import (
	"fmt"
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// Gemini 关闭思考在两条模型线上都不能直接写 thinkingBudget:0（Bifrost
// setThinkingBudgetZeroIfSupported / defaultCanDisableReasoning 规则）：
//   - Gemini 3+：没有真正的关闭开关。零预算会抑制模型挑选工具所需的内部推理
//     （表现为声明了工具却不调用）或直接拒收。改发模型支持的最低 thinkingLevel，
//     不带 includeThoughts 也不带 thinkingBudget。
//   - Gemini 2.5 Pro：思考恒开，服务端拒收 thinkingBudget:0（400）。Bifrost
//     直接省略整个 thinkingConfig，让模型按默认思考预算运行，而不是发一个必拒的 0。
// 其余 Gemini 模型（2.5 Flash / Flash-Lite 等）与未识别模型保持原生 thinkingBudget:0。

// GeminiThinkingOffNeedsLowestLevel 判定关闭思考是否应改写为最低 thinkingLevel。
func GeminiThinkingOffNeedsLowestLevel(model string) bool {
	return IsGemini3PlusModel(model)
}

// GeminiThinkingOffOmitsConfig 判定关闭思考是否应省略整个 thinkingConfig。
func GeminiThinkingOffOmitsConfig(model string) bool {
	if IsGemini3PlusModel(model) {
		return false
	}
	return strings.Contains(openAIBareModelLower(model), "gemini-2.5-pro")
}

// GeminiLowestThinkingLevel 返回目标 Gemini 3+ 模型支持的最低 thinkingLevel。
// 与 Bifrost geminiThinkingLevelSupport 表最低档对齐；未列出的模型按默认阶梯
// [low, medium, high] 取最低档 low。
func GeminiLowestThinkingLevel(model string) string {
	m := openAIBareModelLower(model)
	switch {
	case strings.Contains(m, "gemini-3.1-flash-lite"):
		return "minimal"
	case strings.Contains(m, "gemini-3.6-flash"):
		return "minimal"
	case strings.Contains(m, "gemini-3.5-flash"):
		return "minimal"
	case strings.Contains(m, "gemini-3-flash"):
		return "minimal"
	default:
		return "low"
	}
}

// shapeGeminiThinkingOffModelGate 为上面的编码分支补有损诊断（编码分支在
// gemini/encode_request.go 的 Off() 路径直接按同一谓词产出请求体，不修改
// Thinking 本身，故 EncodeRequest 与 EncodeRequestLossy 请求体保持一致）。
func shapeGeminiThinkingOffModelGate(req *ir.Request, c *noteCollector) {
	if req.Thinking == nil || !req.Thinking.Off() {
		return
	}
	if GeminiThinkingOffNeedsLowestLevel(req.Model) {
		level := GeminiLowestThinkingLevel(req.Model)
		c.replaceLoss("thinking off", fmt.Sprintf(
			"model %s cannot disable thinking (Gemini 3+ has no off switch and zero thinkingBudget breaks or suppresses reasoning); wrote the lowest thinkingLevel %q without thinkingBudget or includeThoughts instead of thinkingBudget 0",
			req.Model, level))
		return
	}
	if GeminiThinkingOffOmitsConfig(req.Model) {
		c.drop("thinking", fmt.Sprintf(
			"model %s rejects thinkingBudget 0 (reasoning cannot be disabled on Gemini 2.5 Pro); omitted thinkingConfig so the request is accepted and the model uses its default thinking budget",
			req.Model))
	}
}
