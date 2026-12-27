package codec

import (
	"fmt"
	"strings"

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

// gemini25BudgetRange 给出 Gemini 2.5 各子型号 thinkingBudget 的合法区间
// （对齐 new-api geminiCapabilitiesFor 与官方模型文档）。只圈 gemini-2.5- 前缀，
// 未识别的模型 ok=false，由调用方原样放行。
func gemini25BudgetRange(model string) (lo, hi int, ok bool) {
	m := strings.ToLower(strings.TrimSpace(model))
	m = strings.TrimPrefix(m, "google/")
	m = strings.TrimPrefix(m, "models/")
	switch {
	case strings.HasPrefix(m, "gemini-2.5-pro"):
		return 128, 32768, true
	case strings.HasPrefix(m, "gemini-2.5-flash-lite"):
		return 512, 24576, true
	case strings.HasPrefix(m, "gemini-2.5-"):
		return 0, 24576, true
	default:
		return 0, 0, false
	}
}

// ClampGemini25ThinkingBudget 把正预算夹进目标 Gemini 2.5 子型号的支持区间。
// 动态预算（-1 等非正值）与非 2.5 模型（如 Gemini 3 显式预算、泛型名）原样保留。
func ClampGemini25ThinkingBudget(model string, budget int) int {
	if budget <= 0 {
		return budget
	}
	lo, hi, ok := gemini25BudgetRange(model)
	if !ok {
		return budget
	}
	if budget < lo {
		return lo
	}
	if budget > hi {
		return hi
	}
	return budget
}

// shapeGemini25ThinkingBudgetClamp 与 gemini/encode_request.go 的正预算夹紧同谓词，
// 保证改写线上 thinkingBudget 时给出有损注记（动态预算 -1 与非 2.5 不报）。
func shapeGemini25ThinkingBudgetClamp(req *ir.Request, c *noteCollector) {
	t := req.Thinking
	if t == nil || !t.On() || t.BudgetTokens <= 0 || !GeminiSupportsThinkingBudget(req.Model) {
		return
	}
	if GeminiNativeThinkingLevel(req.Model, t) != "" {
		return
	}
	clamped := ClampGemini25ThinkingBudget(req.Model, t.BudgetTokens)
	if clamped == t.BudgetTokens {
		return
	}
	lo, hi, _ := gemini25BudgetRange(req.Model)
	c.replaceLoss("thinking budget", fmt.Sprintf(
		"thinking budget %d is outside supported range [%d,%d] for model %s; clamped to %d",
		t.BudgetTokens, lo, hi, req.Model, clamped))
}

// MapGeminiServiceTierRequest 把 IR 请求档位映射到 Gemini 请求级 serviceTier
// 枚举（google-genai ServiceTier：flex/standard/priority/unspecified）。
// auto 是路由兜底偏好、不在 Gemini 请求枚举内（省略即上游默认），返回 ok=false
// 由调用方按无等价档报出；default/standard_only 同属标准容量，归一为 standard。
func MapGeminiServiceTierRequest(tier string) (string, bool) {
	switch tier {
	case "flex", "priority":
		return tier, true
	case "standard", "default", "standard_only":
		return "standard", true
	default:
		return "", false
	}
}
