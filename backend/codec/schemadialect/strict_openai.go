package schemadialect

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// StrictOpenAIResult 是 StrictOpenAI 的结果。
// 未发生改动时 Out 原样返回输入字节（保持缓存前缀字节稳定）。
type StrictOpenAIResult struct {
	Out     []byte
	Changed bool
	// NarrowedAdditionalProps 表示原本显式声明的 additionalProperties:true
	// 或子 schema 被压成 false，属于约束收窄，调用方宜给出有损说明。
	NarrowedAdditionalProps bool
	// Truncated 表示嵌套深度或节点预算耗尽，更深处子树未继续归一。
	Truncated bool
}

const (
	strictMaxDepth = 32
	strictMaxNodes = 4096
)

// StrictOpenAI 按 OpenAI strict=true 的函数参数契约归一 JSON Schema。
//
// 基准对齐官方 openai SDK（openai/lib/_pydantic.py 的 _ensure_strict_json_schema），
// 并补一项跨客户端 schema 的语义保护：
//   - type=object（或带 properties）补 additionalProperties:false；
//   - 带 properties 的对象把 required 设为全部属性键；对原本不在 required 里的
//     可选属性，额外放宽成 nullable（OpenAI 官方 SDK 依赖 Pydantic 预先产出
//     Optional[T]=anyOf[T,null]，第三方直接给 strict schema 时只有 required 没有
//     nullable 会把可选参数变成必填，故在此补宽以保住可选语义）；
//   - 单元素 allOf 解包合并（分支键覆盖同名父键，与官方 update 一致）；
//   - $ref 只在存在兄弟键（len>1）时内联本地引用（#/ 开头），兄弟键优先，
//     带 DFS 环保护防自引用无限展开；
//   - 剔除值为 null 的 default（与官方一致：strict 下无意义且非 null default 保留）；
//   - 递归 $defs、definitions、properties、items、anyOf、allOf；
//   - oneOf 并入 anyOf（已有 anyOf 时排在既有分支之后），因 OpenAI Structured
//     Outputs 不支持 oneOf（openai-agents-python strict_schema.py 同规）。
func StrictOpenAI(raw []byte) (StrictOpenAIResult, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var root map[string]any
	if err := dec.Decode(&root); err != nil || root == nil {
		if err == nil {
			err = fmt.Errorf("strict schema root must be a JSON object")
		}
		return StrictOpenAIResult{Out: raw}, err
	}
	st := &strictState{nodes: strictMaxNodes}
	out := strictWalk(root, root, 0, map[string]bool{}, st)
	if !st.changed {
		return StrictOpenAIResult{Out: raw}, nil
	}
	b, err := json.Marshal(out)
	if err != nil {
		return StrictOpenAIResult{Out: raw}, err
	}
	return StrictOpenAIResult{
		Out:                     b,
		Changed:                 true,
		NarrowedAdditionalProps: st.narrowedAddProps,
		Truncated:               st.truncated,
	}, nil
}

type strictState struct {
	nodes            int
	changed          bool
	narrowedAddProps bool
	truncated        bool
}

func strictWalk(obj map[string]any, root map[string]any, depth int, seen map[string]bool, st *strictState) map[string]any {
	if depth > strictMaxDepth || st.nodes <= 0 {
		st.truncated = true
		return obj
	}
	st.nodes--

	// $defs / definitions 同样按 strict 规则归一（官方 SDK 顺序一致）。
	for _, key := range []string{"$defs", "definitions"} {
		if defs, ok := obj[key].(map[string]any); ok {
			for name, val := range defs {
				if m, isM := val.(map[string]any); isM {
					defs[name] = strictWalk(m, root, depth+1, seen, st)
				}
			}
		}
	}

	// 对象节点：additionalProperties:false + 全属性 required + 可选属性补宽 nullable。
	typStr, _ := obj["type"].(string)
	props, hasProps := obj["properties"].(map[string]any)
	isObject := typStr == "object" || hasProps
	if types, ok := obj["type"].([]any); ok {
		for _, tv := range types {
			if ts, ok := tv.(string); ok && ts == "object" {
				isObject = true
			}
		}
	}
	if isObject {
		if ap, exists := obj["additionalProperties"]; !exists {
			obj["additionalProperties"] = false
			st.changed = true
		} else if b, isB := ap.(bool); !isB || b {
			obj["additionalProperties"] = false
			st.changed = true
			st.narrowedAddProps = true
		}
	}
	if hasProps {
		oldReq := map[string]bool{}
		if list, ok := obj["required"].([]any); ok {
			for _, v := range list {
				if s, ok := v.(string); ok {
					oldReq[s] = true
				}
			}
		}
		keys := make([]string, 0, len(props))
		for k := range props {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if !stringSetEqual(obj["required"], keys) {
			reqList := make([]any, 0, len(keys))
			for _, k := range keys {
				reqList = append(reqList, k)
			}
			obj["required"] = reqList
			st.changed = true
		}
		for _, k := range keys {
			m, ok := props[k].(map[string]any)
			if !ok {
				continue
			}
			if !oldReq[k] {
				m = widenNullable(m)
				props[k] = m
				st.changed = true
			}
			props[k] = strictWalk(m, root, depth+1, seen, st)
		}
	}

	if items, ok := obj["items"].(map[string]any); ok {
		obj["items"] = strictWalk(items, root, depth+1, seen, st)
	}
	// oneOf 不在 OpenAI Structured Outputs 支持列表内（官方 SDK 只对极窄的
	// 判别联合特判转 anyOf；openai-agents-python strict_schema.py 统一把
	// oneOf 并入 anyOf，已有 anyOf 时排在既有分支之后）。先并入 anyOf 再走
	// 下方 anyOf 递归，保证并入的分支同样完成 strict 归一。
	if oneOf, ok := obj["oneOf"].([]any); ok {
		existing, _ := obj["anyOf"].([]any)
		merged := make([]any, 0, len(existing)+len(oneOf))
		merged = append(merged, existing...)
		merged = append(merged, oneOf...)
		obj["anyOf"] = merged
		delete(obj, "oneOf")
		st.changed = true
	}
	if anyOf, ok := obj["anyOf"].([]any); ok {
		for i, v := range anyOf {
			if m, isM := v.(map[string]any); isM {
				anyOf[i] = strictWalk(m, root, depth+1, seen, st)
			}
		}
	}
	if allOf, ok := obj["allOf"].([]any); ok {
		if len(allOf) == 1 {
			if branch, isM := allOf[0].(map[string]any); isM {
				// 先删除 allOf 再拷贝分支键（分支覆盖父键，与官方 update 一致），
				// 再对合并后的节点重跑一遍以归一内联进来的内容。
				merged := map[string]any{}
				for k, v := range obj {
					if k != "allOf" {
						merged[k] = v
					}
				}
				for k, v := range branch {
					merged[k] = v
				}
				st.changed = true
				return strictWalk(merged, root, depth+1, seen, st)
			}
		}
		for i, v := range allOf {
			if m, isM := v.(map[string]any); isM {
				allOf[i] = strictWalk(m, root, depth+1, seen, st)
			}
		}
	}

	// 与官方一致只剔除 default:null；非 null default 保留。
	if v, exists := obj["default"]; exists && v == nil {
		delete(obj, "default")
		st.changed = true
	}

	// $ref 仅在带兄弟键时内联本地指针引用（官方 has_more_than_n_keys(1) 规则）。
	if ref, ok := obj["$ref"].(string); ok && ref != "" && len(obj) > 1 && strings.HasPrefix(ref, "#") && !seen[ref] {
		if resolved, found := resolveLocalRef(root, ref); found {
			// 深拷贝被引用子树：避免合并结果与被引用的 root 子节点共享
			// properties map 指针而形成 Go map 引用环（json.Marshal 会报 cycle）。
			merged := deepCopyMap(resolved)
			for k, v := range obj {
				if k != "$ref" {
					merged[k] = deepCopyValue(v)
				}
			}
			seen[ref] = true
			out := strictWalk(merged, root, depth+1, seen, st)
			delete(seen, ref)
			st.changed = true
			return out
		}
	}

	return obj
}

// widenNullable 把原本可选的属性 schema 放宽为可接受 null，避免被拉进 required 后变成必填。
func widenNullable(m map[string]any) map[string]any {
	cp := map[string]any{}
	for k, v := range m {
		cp[k] = v
	}
	// enum/const 独立于 type 约束值域：只把 type 放宽到含 "null" 时，null 仍被
	// enum/const 排除，null 分支是死分支——可选属性被拉进 required 后事实上
	// 必填，调用方被迫编造值。值域不含 null 时整体包 anyOf 加独立 null 分支
	// （与下面无 type 情形同一处置）；已含 null 则走常规 type 放宽即可。
	if enum, ok := cp["enum"].([]any); ok {
		nullInEnum := false
		for _, v := range enum {
			if v == nil {
				nullInEnum = true
				break
			}
		}
		if !nullInEnum {
			return map[string]any{"anyOf": []any{m, map[string]any{"type": "null"}}}
		}
	}
	if c, hasConst := cp["const"]; hasConst && c != nil {
		return map[string]any{"anyOf": []any{m, map[string]any{"type": "null"}}}
	}
	if anyOf, ok := cp["anyOf"].([]any); ok {
		for _, br := range anyOf {
			if bm, isM := br.(map[string]any); isM {
				if t, ok := bm["type"].(string); ok && t == "null" {
					return cp
				}
			}
		}
		cp["anyOf"] = append(append([]any{}, anyOf...), map[string]any{"type": "null"})
		return cp
	}
	switch t := cp["type"].(type) {
	case string:
		if t != "null" {
			cp["type"] = []any{t, "null"}
		}
	case []any:
		for _, v := range t {
			if s, ok := v.(string); ok && s == "null" {
				return cp
			}
		}
		cp["type"] = append(append([]any{}, t...), "null")
	default:
		// 无 type（如纯 $ref、纯 enum）：包一层 anyOf 并加 null 分支。
		return map[string]any{"anyOf": []any{m, map[string]any{"type": "null"}}}
	}
	return cp
}

func stringSetEqual(v any, sortedKeys []string) bool {
	list, ok := v.([]any)
	if !ok || len(list) != len(sortedKeys) {
		return false
	}
	got := map[string]bool{}
	for _, item := range list {
		s, ok := item.(string)
		if !ok {
			return false
		}
		got[s] = true
	}
	for _, k := range sortedKeys {
		if !got[k] {
			return false
		}
	}
	return true
}

// resolveLocalRef 解析 # 或 #/a/b 形式的本地 JSON Pointer（支持 ~0/~1 转义）。
func resolveLocalRef(root map[string]any, ref string) (map[string]any, bool) {
	if ref == "#" {
		return root, true
	}
	if !strings.HasPrefix(ref, "#/") {
		return nil, false
	}
	parts := strings.Split(ref[2:], "/")
	var cur any = root
	for _, p := range parts {
		p = strings.ReplaceAll(strings.ReplaceAll(p, "~1", "/"), "~0", "~")
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		cur, ok = m[p]
		if !ok {
			return nil, false
		}
	}
	out, ok := cur.(map[string]any)
	return out, ok
}

func deepCopyMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = deepCopyValue(v)
	}
	return out
}

func deepCopyValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		return deepCopyMap(t)
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = deepCopyValue(item)
		}
		return out
	default:
		return v
	}
}
