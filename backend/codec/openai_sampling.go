package codec

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// shapeOpenAIReasoningSampling 剥离 OpenAI 推理模型在实际推理档位下拒收的采样参数。
//
// 依据 Bifrost core/providers/openai/chat.go stripUnsupportedSamplingParams 与
// responses.go samplingParamUnsupported：
//   - OpenAI 推理模型（o1/o3/o4 系、gpt-5/gpt-6 系）在推理开启时拒收 temperature、
//     top_p、logprobs、top_logprobs（上游 400，而非忽略）；Chat Completions 目标
//     还拒收 presence_penalty、frequency_penalty、seed、n>1、stop（Responses
//     目标无这些槽位，不在此列）。
//   - 显式 effort="none"（或出站省略 effort 且模型默认档位就是 none：gpt-5.1~5.4
//     非 -pro 变体）时，gpt-5.x 非 -pro 模型恢复接受上述参数。
//   - "-pro" 变体恒推理，永远拒收。
//   - gpt-oss 虽带推理但接受 temperature/top_p，本整形不把它纳入剥离名单（避免误伤）。
//
// 只在目标协议为 chat_completions 或 responses 时由 ShapeRequest 调用；模型名识别
// 不出上述 OpenAI 推理家族时 fail-open，不动非 OpenAI 兼容端点上的同名参数。
func shapeOpenAIReasoningSampling(req *ir.Request, name string, c *noteCollector) {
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
	// Chat Completions 目标：推理模型在推理开启时同样拒收 presence_penalty、
	// frequency_penalty、logit_bias、seed、n>1 与 stop（上游 400 Unsupported
	// parameter，而非忽略）。依据 Azure OpenAI reasoning 文档的 unsupported 列表
	// （presence_penalty/frequency_penalty 等）与 REST 参考「stop 不支持 o3/
	// o4-mini」，Microsoft Agent Framework OpenAIReasoningChatOptions 把 logit_bias
	// 标注为推理模型不支持（logit_bias: None），以及 TrueFoundry AI Gateway 对
	// OpenAI 推理请求的同款丢弃清单（n(>1)/frequency_penalty/presence_penalty/
	// logit_bias/stop/seed；n:1 为惰性值不丢）。
	// Responses 目标没有这些参数的线格式槽位（编码器本就不写、DescribeLossy
	// 已报不支持），不在此重复剥离。effort=none 的放开由上方早退统一覆盖。
	if name == ProtocolChatCompletions {
		if req.PresencePenalty != nil {
			req.PresencePenalty = nil
			c.drop("presence_penalty", why)
		}
		if req.FrequencyPenalty != nil {
			req.FrequencyPenalty = nil
			c.drop("frequency_penalty", why)
		}
		if len(req.LogitBias) > 0 {
			req.LogitBias = nil
			c.drop("logit_bias", why)
		}
		if req.Seed != nil {
			req.Seed = nil
			c.drop("seed", why)
		}
		if req.Candidates != nil && *req.Candidates > 1 {
			req.Candidates = nil
			c.drop("n", why)
		}
		if len(req.StopSequences) > 0 {
			req.StopSequences = nil
			c.drop("stop", why)
		}
	}
	// Responses 的 include:["message.output_text.logprobs"] 是逐 token 概率的
	// 等价开关，与 top_logprobs 受同一采样拒收契约约束（Bifrost responses.go 同条件
	// 一并剔除）。只精准移除该项、保留其余 include 元素；构建新切片避免原地改共享数组。
	if name == ProtocolResponses {
		var kept []string
		removed := false
		for _, inc := range req.Include {
			if inc == "message.output_text.logprobs" {
				removed = true
				continue
			}
			kept = append(kept, inc)
		}
		if removed {
			req.Include = kept
			c.drop("include", "reasoning model rejects message.output_text.logprobs while reasoning is enabled; removed logprobs entry from include")
		}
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

// shapeChatMaxCompletionKey 在 Chat Completions 目标模型为 OpenAI 推理模型时，
// 把 max_tokens 键切到 max_completion_tokens（复用 IR 的 MaxCompletionKey 开关，
// 编码器据此只写现代键、不写旧键）。
//
// OpenAI Chat Completions 对 o1/o3/o4 与 gpt-5/gpt-6 系列拒收 max_tokens
// （400: Unsupported parameter 'max_tokens' ... use 'max_completion_tokens'），
// 与是否显式开启 thinking 无关；非 OpenAI 推理模型（gpt-4o 或未知别名）保留
// 调用方原有的键名选择，维持跨族投影兼容端点的既有行为。
func shapeChatMaxCompletionKey(req *ir.Request, c *noteCollector) {
	if req.MaxTokens <= 0 || req.MaxCompletionKey {
		return
	}
	if !openAIReasoningRejectsSampling(openAIBareModelLower(req.Model)) {
		return
	}
	req.MaxCompletionKey = true
	c.rewrite("max_tokens", fmt.Sprintf(
		"model %s does not accept legacy max_tokens on Chat Completions, switched to max_completion_tokens with the same token value %d", req.Model, req.MaxTokens))
}

// shapeOpenAIEffortLadder 按 OpenAI 具体模型支持的 reasoning effort 阶梯收窄档位，
// 并把模型拒绝的 reasoning_effort="none"（不可关推理模型上的 Thinking.Off()）改写到
// 最低可用档位。镜像 Bifrost defaultCanDisableReasoning / defaultEffortControl /
// acceptsMinimalEffort / acceptsXHighEffort / acceptsMaxEffort 的名称回退规则：
//   - none：仅 gpt-5 非 -pro 变体支持关闭推理（o1/o3/o4、gpt-6 与所有 -pro 拒收 none）。
//   - minimal：仅最初代 gpt-5 / gpt-5-mini / gpt-5-nano（含日期快照），gpt-5.1+ 移除。
//   - xhigh：gpt-5.2+、gpt-5.3-codex、gpt-5.4+、gpt-6（gpt-5.1 不支持）。
//   - max：gpt-5.6+、gpt-6。
//   - low / medium / high：OpenAI 推理模型通用基础阶梯。
func shapeOpenAIEffortLadder(req *ir.Request, c *noteCollector) {
	t := req.Thinking
	if t == nil {
		return
	}
	m := openAIBareModelLower(req.Model)
	if !openAIReasoningRejectsSampling(m) {
		return
	}
	eff, omitted := openAIWireEffort(t)
	if omitted {
		return
	}
	if eff == "none" {
		if openAICanDisableReasoning(m) {
			return
		}
		t.Enabled = ir.ThinkingOn()
		t.Adaptive = false
		t.Effort = "low"
		t.BudgetTokens = 0
		c.replaceLoss("thinking effort", fmt.Sprintf(
			"model %s does not support disabling reasoning (effort none), rewrote to lowest effort %q so the request is accepted (the model still reasons)", req.Model, "low"))
		return
	}

	ladder := openAIEffortLadderForModel(m)
	allowed := false
	for _, lv := range ladder {
		if lv == eff {
			allowed = true
			break
		}
	}
	if allowed {
		return
	}
	snapped := snapOpenAIEffort(eff, ladder)
	if snapped == "" || snapped == eff {
		return
	}
	t.Effort = snapped
	c.rewrite("thinking effort", fmt.Sprintf(
		"model %s does not accept reasoning effort %q, snapped to supported level %q on its effort ladder [%s]", req.Model, eff, snapped, strings.Join(ladder, ",")))
}

func openAICanDisableReasoning(m string) bool {
	if strings.Contains(m, "-pro") {
		return false
	}
	if strings.Contains(m, "gpt-5") {
		return true
	}
	return !openAIReasoningRejectsSampling(m)
}

func openAIAcceptsMinimalEffort(m string) bool {
	i := strings.Index(m, "gpt-5")
	if i < 0 {
		return false
	}
	rest := m[i+len("gpt-5"):]
	for _, suffix := range []string{"-mini", "-nano"} {
		if strings.HasPrefix(rest, suffix) {
			rest = rest[len(suffix):]
			break
		}
	}
	return rest == "" || strings.HasPrefix(rest, "-2")
}

func openAIAcceptsXHighEffort(m string) bool {
	for _, tok := range []string{"gpt-5.2", "gpt-5.3-codex", "gpt-5.4", "gpt-5.5", "gpt-5.6", "gpt-6"} {
		if strings.Contains(m, tok) {
			return true
		}
	}
	return false
}

func openAIAcceptsMaxEffort(m string) bool {
	return strings.Contains(m, "gpt-5.6") || strings.Contains(m, "gpt-6")
}

// openAIEffortLadderForModel 返回按强度从低到高排列的合法 effort 阶梯（不含 none，
// none 是否可用由 openAICanDisableReasoning 单独处理）。
func openAIEffortLadderForModel(m string) []string {
	ladder := []string{}
	if openAIAcceptsMinimalEffort(m) {
		ladder = append(ladder, "minimal")
	}
	ladder = append(ladder, "low", "medium", "high")
	if openAIAcceptsXHighEffort(m) {
		ladder = append(ladder, "xhigh")
	}
	if openAIAcceptsMaxEffort(m) {
		ladder = append(ladder, "max")
	}
	return ladder
}

var openAIEffortRanks = map[string]int{
	"none": 0, "minimal": 1, "low": 2, "medium": 3, "high": 4, "xhigh": 5, "max": 6,
}

// snapOpenAIEffort 在有序阶梯上向下取最近合法档；目标低于阶梯最低档时上抬到最低档；
// 无法识别的档位字符串返回空串（fail-open，交由原有诊断报出）。
func snapOpenAIEffort(eff string, ladder []string) string {
	targetRank, known := openAIEffortRanks[eff]
	if !known || len(ladder) == 0 {
		return ""
	}
	best := ladder[0]
	for _, lv := range ladder {
		r := openAIEffortRanks[lv]
		if r <= targetRank {
			best = lv
		} else {
			break
		}
	}
	return best
}

// shapeOpenAIReasoningContext 按 Bifrost acceptsAllTurnsContext / defaultReasoningContexts
// 门控 responses reasoning.context：OpenAI 推理模型只收 auto / current_turn，
// 仅 gpt-5.4/5.5/5.6（含 -pro）与 gpt-6 额外接受 all_turns；其余模型带 all_turns
// 上游直接 400（"Supported values are: 'auto' and 'current_turn'"）。与 Bifrost
// responses.go 置 nil 同款处理：删掉 context 让模型用默认上下文范围，并记有损注记。
// 非 OpenAI 推理模型（第三方 Responses 端点等）保持原样透传，不误伤其私有取值。
func shapeOpenAIReasoningContext(req *ir.Request, c *noteCollector) {
	t := req.Thinking
	if t == nil || len(t.Context) == 0 {
		return
	}
	m := openAIBareModelLower(req.Model)
	if !openAIReasoningRejectsSampling(m) {
		return
	}
	var ctxVal string
	if err := json.Unmarshal(t.Context, &ctxVal); err != nil || ctxVal == "" {
		return
	}
	switch ctxVal {
	case "auto", "current_turn":
		return
	case "all_turns":
		if openAIAcceptsAllTurnsContext(m) {
			return
		}
	}
	t.Context = nil
	c.drop("reasoning context", fmt.Sprintf(
		"model %s rejects reasoning.context %q (only auto and current_turn are supported here; all_turns requires gpt-5.4, gpt-5.5, gpt-5.6 or gpt-6), omitted context so the model uses its default context scope",
		req.Model, ctxVal))
}

// openAIAcceptsAllTurnsContext 判定模型是否接受 reasoning.context = "all_turns"
// （Bifrost acceptsAllTurnsContext 同口径）。
func openAIAcceptsAllTurnsContext(m string) bool {
	return strings.Contains(m, "gpt-5.4") ||
		strings.Contains(m, "gpt-5.5") ||
		strings.Contains(m, "gpt-5.6") ||
		strings.Contains(m, "gpt-6")
}
