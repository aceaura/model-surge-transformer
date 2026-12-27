package codec

import (
	"fmt"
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

// isGeminiThinkingLevelModel 判定目标 Gemini 模型是否原生使用 thinkingLevel。
// Gemini 2.x 用 thinkingBudget。
func isGeminiThinkingLevelModel(model string) bool {
	return IsGemini3PlusModel(model)
}

// GeminiNativeThinkingLevel 返回本次 Gemini 出站应原生写入 thinkingLevel 的档位，
// 空串表示仍走 thinkingBudget 数值预算路径。条件与 gemini/encode_request.go 严格同源：
// 目标为 Gemini 3+ 模型、思考开启、客户端未显式给非零 token 预算（budget==0），
// 且 Effort 能映射到受支持的离散档位。编码器与 DescribeLossy 共用此谓词。
func GeminiNativeThinkingLevel(model string, t *ir.ThinkingConfig) string {
	if t == nil || !t.On() || t.BudgetTokens != 0 || !isGeminiThinkingLevelModel(model) {
		return ""
	}
	lv := ThinkingLevelForEffort(t.Effort)
	if lv == "" {
		return ""
	}
	return GeminiClampThinkingLevel(model, lv)
}

// Gemini thinkingLevel 档位阶梯与按模型 rung 表对齐（Bifrost geminiThinkingLevelSupport /
// clampThinkingLevel 规则）：部分 Gemini 3 子型号只支持部分离散档位（如 gemini-3-pro 系
// 只收 low/high，gemini-3.1-pro 只收 low/medium/high 不含 minimal，gemini-3.7-flash
// 不含 minimal）。直接发模型未列出的档位会被上游 400 拒绝；Bifrost 按全序
// [minimal, low, medium, high] 上的索引距离夹到最近受支持 rung，距离相同向上取。
var geminiThinkingLevelsOrder = []string{"minimal", "low", "medium", "high"}

var defaultGeminiThinkingLevels = []string{"low", "medium", "high"}

var geminiThinkingLevelSupport = []struct {
	substr string
	levels []string
}{
	{"gemini-4-argon", []string{"low", "medium", "high"}},
	{"gemini-3.1-flash-lite-image", []string{"minimal", "high"}},
	{"gemini-3.1-flash-lite", []string{"minimal", "low", "medium", "high"}},
	{"gemini-3.7-flash", []string{"low", "medium", "high"}},
	{"gemini-3.6-flash", []string{"minimal", "low", "medium", "high"}},
	{"gemini-3.5-flash-lite", []string{"minimal", "low", "medium", "high"}},
	{"gemini-3.5-flash", []string{"minimal", "low", "medium", "high"}},
	{"gemini-3.1-pro", []string{"low", "medium", "high"}},
	{"gemini-3-flash", []string{"minimal", "low", "medium", "high"}},
	{"gemini-3-pro", []string{"low", "high"}},
}

func geminiSupportedThinkingLevels(model string) []string {
	m := openAIBareModelLower(model)
	for _, entry := range geminiThinkingLevelSupport {
		if strings.Contains(m, entry.substr) {
			return entry.levels
		}
	}
	return defaultGeminiThinkingLevels
}

// GeminiClampThinkingLevel 把已映射到 Gemini 原生四档的 level 夹进目标模型支持的
// rung 集合：支持原值直返；不支持时取全序上距离最近的 rung，平局向上取（Bifrost
// clampThinkingLevel 同款）。level 不属于四档时原样返回由调用方兜底。
func GeminiClampThinkingLevel(model, level string) string {
	baseIdx := -1
	for i, l := range geminiThinkingLevelsOrder {
		if l == level {
			baseIdx = i
			break
		}
	}
	if baseIdx < 0 {
		return level
	}
	rungs := geminiSupportedThinkingLevels(model)
	best := ""
	bestDist := 1 << 30
	for _, r := range rungs {
		rIdx := -1
		for i, l := range geminiThinkingLevelsOrder {
			if l == r {
				rIdx = i
				break
			}
		}
		if rIdx < 0 {
			continue
		}
		d := baseIdx - rIdx
		if d < 0 {
			d = -d
		}
		// 严格小于才替换：距离相同时保留先扫到的更高档（rungs 升序排列时
		// 显式按索引平局向上判定，避免依赖 rungs 顺序）。
		if best == "" || d < bestDist || (d == bestDist && rIdx > geminiLevelIndex(best)) {
			best = r
			bestDist = d
		}
	}
	if best == "" {
		return level
	}
	return best
}

func geminiLevelIndex(level string) int {
	for i, l := range geminiThinkingLevelsOrder {
		if l == level {
			return i
		}
	}
	return -1
}

// shapeGeminiThinkingLevelLadder 为 GeminiNativeThinkingLevel 里的按模型 rung 夹紧
// 补一条无损注记（编码与诊断共用 GeminiNativeThinkingLevel，不额外改 IR 字段）。
func shapeGeminiThinkingLevelLadder(req *ir.Request, c *noteCollector) {
	t := req.Thinking
	if t == nil || !t.On() || t.BudgetTokens != 0 || !isGeminiThinkingLevelModel(req.Model) {
		return
	}
	raw := ThinkingLevelForEffort(t.Effort)
	if raw == "" {
		return
	}
	clamped := GeminiClampThinkingLevel(req.Model, raw)
	if clamped != raw {
		c.rewrite("thinking effort", fmt.Sprintf(
			"thinkingLevel %q is not a supported rung on model %s, clamped to the nearest supported level %q",
			raw, req.Model, clamped))
	}
}
