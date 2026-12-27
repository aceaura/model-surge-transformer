package codec

import (
	"fmt"
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// shapeAnthropicThinkingModelCaps 按 Anthropic 具体模型的思考与 effort 能力整形请求。
//
// 依据 Bifrost core/providers/anthropic/utils.go 的模型能力表与官方报错契约：
//   - adaptive（thinking.type="adaptive"）只在 Opus 4.6/4.7+、Sonnet 4.6/5+、
//     Haiku 5+、Fable/Mythos 上支持；Opus 4.5、Sonnet 4.5/4、Haiku 4.5、3.x 收到
//     adaptive 会 400。降级为 enabled 并给出合法 budget_tokens（缺省按原 effort
//     折算，随后由 shapeParams 夹紧到 [1024, max_tokens) 或按既有规则丢弃）。
//   - adaptive-only 代际（Opus 4.7/4.8/5+、Sonnet 5+、Haiku 5+、Fable/Mythos，
//     不含仍收 enabled 的 Mythos Preview）移除了 thinking.type="enabled"，
//     收到 enabled 报 "thinking.type.enabled is not supported for this model"。
//     把 enabled 改写为 adaptive，思考深度交给模型自主或 output_config.effort。
//   - Fable/Mythos 家族（及 Opus/Sonnet 5.5）思考恒开，拒收 thinking.type="disabled"。
//     省略 thinking 的 disabled 标记（Enabled 置 nil，保留 Effort 供 output_config
//     继续使用）让请求通过，并记一条有损说明（模型仍会思考）。
//   - output_config.effort 是模型门控参数：不支持原生 effort 的模型（如 Sonnet 4.5、
//     Haiku 4.5、3.x）剥离 effort，避免上游 400；若处于非 adaptive 的开启思考态，
//     把档位折算进 budget_tokens 保住思考深度意图（记有损 replaced）。支持原生
//     effort 的模型再按其阶梯收窄（Opus 4.5 只有 low/medium/high；4.6 加 max；
//     4.7+/5+/Fable 加 xhigh）。
//
// 未识别的模型名（如测试占位 "m" 或网关别名）一律 fail-open 不改写：只有名称里
// 能识别出 opus/sonnet/haiku/fable/mythos 家族时才套用上述规则（兼容 Bedrock/Vertex
// 的 us.anthropic.claude-... 与 anthropic/claude-... 前缀）。
func shapeAnthropicThinkingModelCaps(req *ir.Request, caps Capabilities, c *noteCollector) {
	t := req.Thinking
	if t == nil {
		return
	}

	// thinking.display 非 beta 合法值只有 "summarized" / "omitted"（官方
	// anthropic SDK ThinkingConfigEnabledParam / ThinkingConfigAdaptiveParam
	// 的 Literal 集合）。客户端经 Anthropic 原生入站或 ExtraParams 可能带入
	// 需 beta 头的 "updates" 或任意拼写，原样写出会被上游 400 拒绝；省略
	// display 让模型用各自默认回显形态，保住请求。
	if t.Display != "" && t.Display != "summarized" && t.Display != "omitted" {
		c.drop("thinking.display", fmt.Sprintf(
			"thinking display %q is not one of Anthropic's non-beta values summarized or omitted, omitted display so the request is not rejected", t.Display))
		t.Display = ""
	}
	m := strings.ToLower(req.Model)
	if !anthropicFamilyRecognized(m) {
		return
	}

	// 明确关闭思考：对恒开思考的模型（或 Opus 5 / Haiku 5 在 xhigh/max
	// effort 下）省略 disabled 而非发送 disabled。
	if t.Off() {
		if anthropicRejectsDisabledThinking(m, t.Effort) {
			t.Enabled = nil
			t.Adaptive = false
			eff := strings.ToLower(strings.TrimSpace(t.Effort))
			c.drop("thinking.type disabled", fmt.Sprintf(
				"model %s rejects disabled thinking (always-on family or effort %q on Opus 5/Haiku 5), omitted the disabled thinking flag so the request is accepted (the model may still think)", req.Model, eff))
		} else if eff := strings.ToLower(strings.TrimSpace(t.Effort)); eff != "" && eff != "none" {
			// 关闭思考存活的模型上，output_config.effort 仍受模型支持与阶梯约束：
			// 不支持 effort 的模型（Haiku 4.5 / Sonnet 4.5 / 3.x 等）即使 disabled 也 400。
			if !anthropicSupportsNativeEffort(m) {
				t.Effort = ""
				c.drop("thinking effort", fmt.Sprintf(
					"model %s does not support the output_config.effort parameter, removed effort from disabled thinking so the request is accepted", req.Model))
			} else if snapped := snapAnthropicEffort(eff, anthropicEffortLadder(m)); snapped != "" && snapped != eff {
				t.Effort = snapped
				c.rewrite("thinking effort", fmt.Sprintf(
					"model %s does not accept effort %q on its output_config.effort ladder, snapped down to the nearest supported level %q", req.Model, eff, snapped))
			}
		}
		return
	}

	origEffort := t.Effort

	// 1) thinking.type 模型门控（先于 effort：降级后形态决定了预算是否已就位）。
	if t.On() {
		switch {
		case t.Adaptive && !anthropicSupportsAdaptiveThinking(m):
			t.Adaptive = false
			if t.BudgetTokens <= 0 {
				t.BudgetTokens = anthropicBudgetFromEffort(origEffort, req.MaxTokens, caps)
			}
			c.rewrite("thinking.type", fmt.Sprintf(
				"model %s does not support adaptive thinking, rewrote to enabled with budget_tokens=%d", req.Model, t.BudgetTokens))
		case !t.Adaptive && anthropicRejectsEnabledThinking(m):
			t.Adaptive = true
			t.BudgetTokens = 0
			c.rewrite("thinking.type", fmt.Sprintf(
				"model %s removed extended thinking with budget_tokens and only accepts adaptive thinking, rewrote to adaptive", req.Model))
		}
	}

	// 2) output_config.effort 模型门控与阶梯对齐。
	if eff := strings.ToLower(strings.TrimSpace(t.Effort)); eff != "" && eff != "none" {
		if !anthropicSupportsNativeEffort(m) {
			t.Effort = ""
			if t.On() && !t.Adaptive {
				if t.BudgetTokens <= 0 {
					t.BudgetTokens = anthropicBudgetFromEffort(eff, req.MaxTokens, caps)
				}
				c.replaceLoss("thinking effort", fmt.Sprintf(
					"model %s does not support the output_config.effort parameter, carried effort %q via enabled thinking budget_tokens=%d instead", req.Model, eff, t.BudgetTokens))
			} else {
				c.drop("thinking effort", fmt.Sprintf(
					"model %s does not support the output_config.effort parameter, removed effort so the request is accepted", req.Model))
			}
		} else if snapped := snapAnthropicEffort(eff, anthropicEffortLadder(m)); snapped != "" && snapped != eff {
			t.Effort = snapped
			c.rewrite("thinking effort", fmt.Sprintf(
				"model %s does not accept effort %q on its output_config.effort ladder, snapped down to the nearest supported level %q", req.Model, eff, snapped))
		}
	}
}

func anthropicFamilyRecognized(m string) bool {
	for _, tok := range []string{"opus", "sonnet", "haiku", "fable", "mythos"} {
		if strings.Contains(m, tok) {
			return true
		}
	}
	return false
}

func anthropicIsOpus47Plus(m string) bool {
	return strings.Contains(m, "opus") &&
		(strings.Contains(m, "4-7") || strings.Contains(m, "4.7") ||
			strings.Contains(m, "4-8") || strings.Contains(m, "4.8") ||
			strings.Contains(m, "opus-5"))
}

func anthropicIsFableFamily(m string) bool {
	return strings.Contains(m, "fable") || strings.Contains(m, "mythos")
}

func anthropicIsMythosPreview(m string) bool {
	return strings.Contains(m, "mythos") && strings.Contains(m, "preview")
}

// anthropicSupportsAdaptiveThinking 镜像 Bifrost DefaultSupportsAdaptiveThinking。
func anthropicSupportsAdaptiveThinking(m string) bool {
	if anthropicIsOpus47Plus(m) || strings.Contains(m, "sonnet-5") ||
		strings.Contains(m, "haiku-5") || anthropicIsFableFamily(m) {
		return true
	}
	if !strings.Contains(m, "4-6") && !strings.Contains(m, "4.6") {
		return false
	}
	return strings.Contains(m, "opus") || strings.Contains(m, "sonnet")
}

// anthropicAdaptiveOnlyModel 镜像 Bifrost DefaultAdaptiveOnlyThinking：
// Opus 4.7/4.8/5+、Sonnet 5+、Haiku 5+、Fable/Mythos（含 Mythos Preview）。
func anthropicAdaptiveOnlyModel(m string) bool {
	return anthropicIsOpus47Plus(m) || strings.Contains(m, "sonnet-5") ||
		strings.Contains(m, "haiku-5") || anthropicIsFableFamily(m)
}

// anthropicRejectsEnabledThinking 镜像 Bifrost RejectsEnabledThinking（AdaptiveOnly && !MythosPreview）。
func anthropicRejectsEnabledThinking(m string) bool {
	return anthropicAdaptiveOnlyModel(m) && !anthropicIsMythosPreview(m)
}

// shapeAnthropicAdaptiveSampling 剥离 adaptive-only 代际模型拒收的采样参数。
//
// Bifrost core/providers/anthropic/chat.go（以及上游 400 契约）：
// “Opus 4.7+ and the Fable/Mythos family reject temperature, top_p, and top_k
// with a 400 error.” 这一拒收不取决于调用方是否显式传了 thinking：这些模型的
// 默认思考态就是 adaptive，即使请求里 thinking 缺席也照样拒收 temperature /
// top_p / top_k（Mythos Preview 虽仍收 thinking.type="enabled"，同样属于
// DefaultAdaptiveOnlyThinking 家族）。而通用 shapeParams 只在 thinking 开启时
// 剥离 temperature/top_p，且从不剥离 top_k，因此需要按模型代际单独门控。
// 未识别出 Claude 家族的模型名 fail-open，与既有整形纪律一致。
func shapeAnthropicAdaptiveSampling(req *ir.Request, c *noteCollector) {
	m := strings.ToLower(req.Model)
	if !anthropicFamilyRecognized(m) || !anthropicAdaptiveOnlyModel(m) {
		return
	}
	why := fmt.Sprintf("model %s rejects sampling parameters on its adaptive-only generation even when thinking is omitted, removed sampling parameter so the request is not rejected", req.Model)
	if req.Temperature != nil {
		req.Temperature = nil
		c.drop("temperature", why)
	}
	if req.TopP != nil {
		req.TopP = nil
		c.drop("top_p", why)
	}
	if req.TopK != nil {
		req.TopK = nil
		c.drop("top_k", why)
	}
}

// anthropicRejectsDisabledThinking 镜像 Bifrost RejectsDisabledThinking 的
// 模型名回退规则：Fable/Mythos 与 Opus/Sonnet 5.5 恒拒 disabled；Opus 5 与
// Haiku 5 在 effort 为 xhigh 或 max 时也拒 disabled（上游 400）。
func anthropicRejectsDisabledThinking(m, effort string) bool {
	if anthropicIsFableFamily(m) {
		return true
	}
	for _, tok := range []string{"opus-5-5", "opus-5.5", "sonnet-5-5", "sonnet-5.5"} {
		if strings.Contains(m, tok) {
			return true
		}
	}
	if strings.Contains(m, "opus-5") || strings.Contains(m, "haiku-5") {
		switch strings.ToLower(strings.TrimSpace(effort)) {
		case "xhigh", "max":
			return true
		}
	}
	return false
}

// anthropicSupportsNativeEffort 镜像 Bifrost DefaultSupportsNativeEffort。
func anthropicSupportsNativeEffort(m string) bool {
	if anthropicIsFableFamily(m) || strings.Contains(m, "sonnet-5") ||
		strings.Contains(m, "opus-5") || strings.Contains(m, "haiku-5") {
		return true
	}
	if strings.Contains(m, "haiku") {
		return false
	}
	if strings.Contains(m, "opus") {
		for _, v := range []string{"4-5", "4.5", "4-6", "4.6", "4-7", "4.7", "4-8", "4.8"} {
			if strings.Contains(m, v) {
				return true
			}
		}
		return false
	}
	if strings.Contains(m, "sonnet") {
		return strings.Contains(m, "4-6") || strings.Contains(m, "4.6")
	}
	return false
}

// anthropicEffortLadder 镜像 Bifrost DefaultEffortControl 支持的档位阶梯（按强度升序）。
func anthropicEffortLadder(m string) []string {
	ladder := []string{"low", "medium", "high"}
	if anthropicIsOpus47Plus(m) || strings.Contains(m, "sonnet-5") ||
		strings.Contains(m, "haiku-5") || anthropicIsFableFamily(m) {
		return append(ladder, "xhigh", "max")
	}
	if anthropicSupportsAdaptiveThinking(m) {
		return append(ladder, "max")
	}
	return ladder
}

// snapAnthropicEffort 返回 eff 在 ladder 内向下对齐后的档位；已在 ladder 或无法定位时原样返回。
func snapAnthropicEffort(eff string, ladder []string) string {
	order := []string{"low", "medium", "high", "xhigh", "max"}
	pos := -1
	for i, lv := range order {
		if lv == eff {
			pos = i
			break
		}
	}
	if pos < 0 {
		return eff
	}
	for _, lv := range ladder {
		if lv == eff {
			return eff
		}
	}
	best := ""
	bestPos := -1
	for _, lv := range ladder {
		for i, o := range order {
			if o == lv && i <= pos && i > bestPos {
				best = lv
				bestPos = i
			}
		}
	}
	return best
}

// anthropicBudgetFromEffort 与 anthropic/encode_request.go 的 budgetForEffort 同规则：
// 按目标 max_tokens（未给时取协议默认上限）的比例折算，钳到下限以上且严格小于 maxTokens。
func anthropicBudgetFromEffort(effort string, maxTokens int, caps Capabilities) int {
	ratio := 0.5
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "low", "minimal":
		ratio = 0.2
	case "high", "max", "xhigh":
		ratio = 0.8
	}
	if maxTokens <= 0 {
		if defMax, ok, err := MaxTokensFor(0, caps); err == nil && ok {
			maxTokens = defMax
		} else {
			maxTokens = 4096
		}
	}
	budget := int(float64(maxTokens) * ratio)
	minBudget := caps.MinThinkingBudget
	if minBudget <= 0 {
		minBudget = 1024
	}
	if budget < minBudget {
		budget = minBudget
	}
	if budget >= maxTokens {
		budget = maxTokens - 1
	}
	return budget
}
