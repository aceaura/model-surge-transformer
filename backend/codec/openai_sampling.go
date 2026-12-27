package codec

import (
	"fmt"
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// shapeOpenAIReasoningSampling 剥离 OpenAI 推理模型在实际推理档位下拒收的采样参数。
//
// 依据 Bifrost core/providers/openai/chat.go stripUnsupportedSamplingParams 与
// responses.go samplingParamUnsupported：
//   - OpenAI 推理模型（o1/o3/o4 系、gpt-5/gpt-6 系）在推理开启时拒收 temperature、
//     top_p、logprobs、top_logprobs（上游 400，而非忽略）。
//   - 显式 effort="none"（或出站省略 effort 且模型默认档位就是 none：gpt-5.1~5.4
//     非 -pro 变体）时，gpt-5.x 非 -pro 模型恢复接受上述参数。
//   - "-pro" 变体恒推理，永远拒收。
//   - gpt-oss 虽带推理但接受 temperature/top_p，本整形不把它纳入剥离名单（避免误伤）。
//
// 只在目标协议为 chat_completions 或 responses 时由 ShapeRequest 调用；模型名识别
// 不出上述 OpenAI 推理家族时 fail-open，不动非 OpenAI 兼容端点上的同名参数。
func shapeOpenAIReasoningSampling(req *ir.Request, c *noteCollector) {
	m := openAIBareModelLower(req.Model)
	if !openAIReasoningRejectsSampling(m) {
		return
	}
	effort, effortOmitted := openAIWireEffort(req.Thinking)
	effortIsNone := effort == "none" || (effortOmitted && !openAIOmittedEffortReasons(m))
	// 与 Bifrost 名称回退一致：只有 gpt-5.x（带小数点版本）非 pro 在 effort=none 时放开。
	if strings.Contains(m, "gpt-5.") && effortIsNone && !strings.Contains(m, "-pro") {
		return
	}
	why := fmt.Sprintf("model %s rejects sampling parameters at reasoning effort %q (OpenAI reasoning models only accept default sampling while reasoning is off)", req.Model, openAIEffortLabel(effort, effortOmitted))
	if req.Temperature != nil {
		req.Temperature = nil
		c.drop("temperature", why)
	}
	if req.TopP != nil {
		req.TopP = nil
		c.drop("top_p", why)
	}
	if req.LogProbs != nil {
		req.LogProbs = nil
		c.drop("logprobs", why)
	}
	if req.TopLogProbs != nil {
		req.TopLogProbs = nil
		c.drop("top_logprobs", why)
	}
}

func openAIBareModelLower(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	if idx := strings.LastIndex(m, "/"); idx >= 0 && idx+1 < len(m) {
		m = m[idx+1:]
	}
	return m
}

// openAIReasoningRejectsSampling 镜像 Bifrost IsOpenAIReasoningModel 的名称检测，
// 排除 gpt-oss（gpt-oss 接受 temperature/top_p）。
func openAIReasoningRejectsSampling(m string) bool {
	if m == "" || strings.Contains(m, "gpt-oss") {
		return false
	}
	for _, prefix := range []string{"o1", "o3", "o4"} {
		if strings.HasPrefix(m, prefix) {
			if len(m) == len(prefix) || m[len(prefix)] == '-' || m[len(prefix)] == '_' {
				return true
			}
		}
		if strings.Contains(m, "-"+prefix+"-") || strings.Contains(m, "_"+prefix+"_") ||
			strings.HasSuffix(m, "-"+prefix) || strings.HasSuffix(m, "_"+prefix) {
			return true
		}
	}
	return strings.Contains(m, "gpt-5") || strings.Contains(m, "gpt-6")
}

// openAIWireEffort 返回与出站编码器实际写出的 reasoning effort 一致的档位，
// 第二个返回值为 true 表示线上省略了 effort 字段。
func openAIWireEffort(t *ir.ThinkingConfig) (string, bool) {
	if t == nil {
		return "", true
	}
	switch {
	case t.Off():
		return "none", false
	case t.On():
		eff := strings.ToLower(strings.TrimSpace(t.Effort))
		if eff == "" {
			// 与 chatcompletions/responses 编码器共用的 effortForBudget 阈值一致。
			switch {
			case t.BudgetTokens <= 0:
				return "medium", false
			case t.BudgetTokens < 4096:
				return "low", false
			case t.BudgetTokens < 16384:
				return "medium", false
			default:
				return "high", false
			}
		}
		return eff, false
	default:
		return "", true
	}
}

// openAIOmittedEffortReasons 镜像 Bifrost omittedEffortReasons + defaultReasoningEffort：
// gpt-5.1~5.4（非 -pro）省略 effort 时默认为 "none"（不推理），其余推理模型默认 medium/high。
func openAIOmittedEffortReasons(m string) bool {
	if strings.Contains(m, "-pro") {
		return true
	}
	for _, v := range []string{"gpt-5.1", "gpt-5.2", "gpt-5.3", "gpt-5.4"} {
		if strings.Contains(m, v) {
			return false
		}
	}
	return true
}

func openAIEffortLabel(effort string, omitted bool) string {
	if omitted {
		return "default"
	}
	return effort
}
