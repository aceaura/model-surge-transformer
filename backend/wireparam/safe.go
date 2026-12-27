package wireparam

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// Policy 描述 ApplySafe 的目标侧守卫参数。
type Policy struct {
	// Protocol 目标协议名（仅作诊断/说明上下文，不决定键名规则）。
	Protocol string
	// MinThinkingBudget 目标协议推理预算下限（Anthropic 1024，0 表示无下限）。
	MinThinkingBudget int
	// MaxTemperature 目标协议温度上限（0 表示不检查温度上限）。
	MaxTemperature float64
	// ThinkingExcludesSampling 思考开启时是否排斥 temperature/top_p。
	ThinkingExcludesSampling bool
	// AllowStructuralOverride 允许 R1 结构容器（messages/tools 等）被覆盖。
	// 默认 false：结构容器由 IR/Sanitize/Shape 生成，覆盖会破坏工具配对。
	AllowStructuralOverride bool
}

// structuralKeys 是 R1 结构对话/工具容器（以四家原生键名合并，仍只挡顶层）。
var structuralKeys = map[string]bool{
	"messages":          true,
	"input":             true,
	"system":            true,
	"instructions":      true,
	"tools":             true,
	"functions":         true,
	"systemInstruction": true,
	"contents":          true,
}

// ApplySafe 在 Apply 的合并语义之上加三层安全守卫（设计 §16.8.2）：
//
//  1. R0 保留键（model/stream/stream_options/alt）同时挡 overrides 与 defaults；
//     R1 结构容器默认同样禁止被 defaults/overrides 注入或改写（除非显式开启
//     AllowStructuralOverride）。被拦的键只记说明（不拼值），不令整个目标失败。
//  2. 合并后立即执行 wire 级不变量检查（thinking budget 上下限与 < max_tokens、
//     思考与采样互斥、max_tokens 正值、temperature 范围）。若覆盖/默认值引入
//     非法组合，回退涉及键到原 body（Shape 后合法值）并产出以 "dropped " 开头
//     的有损说明（映射 SeverityLoss，Strict 终检必拒；Compatibility 也不会把
//     必吃上游 400 的组合发出去）。
func ApplySafe(body, defaults, overrides json.RawMessage, policy Policy) (json.RawMessage, []string, error) {
	if len(defaults) == 0 && len(overrides) == 0 {
		return body, nil, nil
	}
	root, err := decodeObject(body, "request body")
	if err != nil {
		return nil, nil, err
	}
	if root == nil {
		return nil, nil, fmt.Errorf("paramover: request body must be a json object")
	}
	def, err := decodeObject(defaults, "defaults")
	if err != nil {
		return nil, nil, err
	}
	over, err := decodeObject(overrides, "overrides")
	if err != nil {
		return nil, nil, err
	}
	// base 保存编码器（已过 Shape）的原始合法值快照，用于不变量回退。
	base, err := decodeObject(body, "request body")
	if err != nil {
		return nil, nil, err
	}

	var notes []string
	notes = append(notes, dropReserved(over)...)
	notes = append(notes, filterUnsafeKeys(def, "ignored default of ", policy)...)
	notes = append(notes, filterUnsafeKeys(over, "ignored override of ", policy)...)

	applyDefaults(root, def)
	applyOverrides(root, over)

	notes = append(notes, repairInvariants(root, base, over, def, policy)...)

	out, err := encodeObject(root)
	if err != nil {
		return nil, nil, err
	}
	sort.Strings(notes)
	return out, notes, nil
}

func filterUnsafeKeys(m map[string]any, prefix string, policy Policy) []string {
	if len(m) == 0 {
		return nil
	}
	var notes []string
	for k := range m {
		var what string
		switch {
		case reservedKeys[k] != "":
			what = "it is " + reservedKeys[k] + ", not a client parameter"
		case structuralKeys[k] && !policy.AllowStructuralOverride:
			what = "structural conversation/tool container is governed by IR and Shape, not parameter defaults/overrides"
		default:
			continue
		}
		delete(m, k)
		notes = append(notes, prefix+k+": "+what)
	}
	return notes
}

// touched 判断顶层键是否被 defaults 或 overrides 触碰。
func touched(k string, over, def map[string]any) bool {
	_, inO := over[k]
	_, inD := def[k]
	return inO || inD
}

func numberOf(v any) (float64, bool) {
	switch n := v.(type) {
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	case float64:
		return n, true
	default:
		return 0, false
	}
}

func thinkingEnabled(root map[string]any) bool {
	th, ok := root["thinking"].(map[string]any)
	if !ok || th == nil {
		return false
	}
	t, _ := th["type"].(string)
	return t == "enabled" || t == "adaptive"
}

// invariantViolation 返回首个需要回退的顶层键集合与原因；nil 表示通过。
func invariantViolation(root map[string]any, policy Policy) (keys []string, why string) {
	if mt, ok := root["max_tokens"]; ok {
		if v, ok := numberOf(mt); ok && v <= 0 {
			return []string{"max_tokens"}, "max_tokens must be positive"
		}
	}
	if policy.MaxTemperature > 0 {
		if tv, ok := root["temperature"]; ok {
			if v, ok := numberOf(tv); ok && (v < 0 || v > policy.MaxTemperature) {
				return []string{"temperature"}, fmt.Sprintf("temperature outside [0, %g]", policy.MaxTemperature)
			}
		}
	}

	thObj, _ := root["thinking"].(map[string]any)
	if thinkingEnabled(root) && thObj != nil {
		maxT, hasMax := numberOf(root["max_tokens"])
		if bv, ok := numberOf(thObj["budget_tokens"]); ok {
			if hasMax && bv >= maxT {
				return []string{"thinking", "max_tokens"},
					fmt.Sprintf("budget_tokens %g must be less than max_tokens %g", bv, maxT)
			}
			if policy.MinThinkingBudget > 0 && bv > 0 && bv < float64(policy.MinThinkingBudget) {
				return []string{"thinking", "max_tokens"},
					fmt.Sprintf("budget_tokens %g below minimum %d", bv, policy.MinThinkingBudget)
			}
		}
		if policy.ThinkingExcludesSampling {
			_, hasTemp := root["temperature"]
			_, hasTopP := root["top_p"]
			if hasTemp || hasTopP {
				return []string{"thinking", "temperature", "top_p"},
					"sampling parameters temperature/top_p cannot coexist with enabled thinking"
			}
		}
	}
	return nil, ""
}

// repairInvariants 对覆盖引入的非法 wire 组合逐轮回退相关顶层键到 base。
// 每轮回退一组顶层键，base 本身已过 Shape 合法，因此有限步内必然收敛。
func repairInvariants(root, base, over, def map[string]any, policy Policy) []string {
	var notes []string
	restored := map[string]bool{}
	for pass := 0; pass < 6; pass++ {
		keys, why := invariantViolation(root, policy)
		if keys == nil {
			return notes
		}
		var touchedKeys []string
		var keysCopy []string
		for _, k := range keys {
			keysCopy = append(keysCopy, k)
			if touched(k, over, def) && !restored[k] {
				touchedKeys = append(touchedKeys, k)
			}
		}
		if len(touchedKeys) == 0 {
			// 与覆盖无关（如 overrides 里改的是别的键，但改动后的 temperature
			// 与原 thinking 互斥时 temperature 不在 keys 首项的边角情形），
			// 若当前键均非本次配置触碰则不再回退 base 原貌。
			anyTouched := false
			for _, k := range keysCopy {
				if touched(k, over, def) {
					anyTouched = true
				}
			}
			if !anyTouched {
				return notes
			}
			// 有 touched 键但都已回过一轮仍冲突：把整组强制回退 base。
			touchedKeys = keysCopy
		}
		sort.Strings(touchedKeys)
		for _, k := range touchedKeys {
			restored[k] = true
			if bv, exists := base[k]; exists {
				root[k] = deepCopyJSON(bv)
			} else {
				delete(root, k)
			}
		}
		notes = append(notes, fmt.Sprintf(
			"dropped override value(s) for %s: %s, restored the Shape-valid value",
			strings.Join(touchedKeys, "/"), why))
	}
	return notes
}

func deepCopyJSON(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = deepCopyJSON(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = deepCopyJSON(val)
		}
		return out
	default:
		return x
	}
}
