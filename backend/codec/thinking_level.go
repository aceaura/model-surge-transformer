package codec

import (
	"strconv"
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// ThinkingLevelForEffort 把 IR Effort 映射为 Gemini 3 thinkingConfig.thinkingLevel
// 原生档位（OpenRouter 规则：minimal/low/medium/high 直传，xhigh/max 向下收进 high）。
// 未识别档位或 "none" 返回空串，由调用方走既有预算折算兜底。
func ThinkingLevelForEffort(effort string) string {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "minimal":
		return "minimal"
	case "low":
		return "low"
	case "medium":
		return "medium"
	case "high":
		return "high"
	case "xhigh", "max":
		return "high"
	default:
		return ""
	}
}

// isGeminiThinkingLevelModel 判定目标 Gemini 模型是否原生使用 thinkingLevel
// （Gemini 3 及更高主版本：gemini-3-pro、gemini-3-flash、gemini-3.1-pro 等；
// 兼容 OpenRouter 前缀 google/gemini-3-...）。Gemini 2.x 用 thinkingBudget。
func isGeminiThinkingLevelModel(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	m = strings.TrimPrefix(m, "google/")
	if !strings.HasPrefix(m, "gemini-") {
		return false
	}
	rest := m[len("gemini-"):]
	i := 0
	for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
		i++
	}
	if i == 0 {
		return false
	}
	major, err := strconv.Atoi(rest[:i])
	return err == nil && major >= 3
}

// GeminiNativeThinkingLevel 返回本次 Gemini 出站应原生写入 thinkingLevel 的档位，
// 空串表示仍走 thinkingBudget 数值预算路径。条件与 gemini/encode_request.go 严格同源：
// 目标为 Gemini 3+ 模型、思考开启、客户端未显式给非零 token 预算（budget==0），
// 且 Effort 能映射到受支持的离散档位。编码器与 DescribeLossy 共用此谓词。
func GeminiNativeThinkingLevel(model string, t *ir.ThinkingConfig) string {
	if t == nil || !t.On() || t.BudgetTokens != 0 || !isGeminiThinkingLevelModel(model) {
		return ""
	}
	return ThinkingLevelForEffort(t.Effort)
}
