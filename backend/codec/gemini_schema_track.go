package codec

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// Gemini 原生 JSON Schema 双轨（R7-A1）：
// 传统 parameters / responseSchema 槽位只收 OpenAPI 3.0 子集（类型大写、禁 $ref/$defs、
// 白名单外关键字会被剥掉），而 Gemini 2.x+ 新槽位 parametersJsonSchema / responseJsonSchema
// 收标准 JSON Schema（小写 type、原生 $ref/$defs、additionalProperties、const、联合类型）。
//
// 模型准入与 LiteLLM common_utils.py _name_takes_response_json_schema 对齐：
// 名字含 "gemini-" 且不命中旧代命名（gemini-1* / gemini-exp / gemini-pro / gemini-flash）。
var geminiLegacyJSONSchemaModelRe = regexp.MustCompile(`gemini-(?:1(?:\.\d+)?|exp|pro|flash)(?:-|$)`)

// GeminiSupportsJSONSchemaTrack 报告该 Gemini 目标模型名是否允许走原生 JSON Schema 槽。
func GeminiSupportsJSONSchemaTrack(model string) bool {
	m := strings.ToLower(model)
	return strings.Contains(m, "gemini-") && !geminiLegacyJSONSchemaModelRe.MatchString(m)
}

// 本仓 Gemini OpenAPI 槽位实际放行的关键字（与 gemini/codec.go SchemaDialect.Allow 同步）。
var geminiOpenAPIAllowedKeys = map[string]bool{
	"anyOf": true, "default": true, "description": true, "enum": true, "example": true,
	"format": true, "items": true, "maxProperties": true, "maximum": true,
	"minProperties": true, "minimum": true, "nullable": true, "pattern": true,
	"properties": true, "propertyOrdering": true, "required": true, "type": true,
}

// GeminiResponseJSONSchemaNorm 是 Gemini misfit responseJsonSchema 归一结果。
// Google 官方 Structured Output 指南明确：编译期忽略 allOf、把 oneOf 当非互斥 anyOf、
// 忽略带兄弟 type 的 anyOf。切轨到 responseJsonSchema 本身保留 $defs/$ref 是正确设计，
// 但不能把这些会被忽略/弱化的构造静默透传且零注记。
type GeminiResponseJSONSchemaNorm struct {
	Out                 []byte
	Changed             bool
	DroppedAllOf        bool
	FoldedOneOf         bool
	IgnoredSiblingUnion bool
}

// NormalizeGeminiResponseJSONSchema 归一 responseJsonSchema 上 Google 会忽略/弱化的构造：
//   - 递归移除 allOf（不猜合并语义）；
//   - oneOf 折叠进 anyOf（保留并集语义，非互斥由注记上报）；
//   - 带兄弟 type 的 anyOf 保持保守底线（不改结构，置 IgnoredSiblingUnion 供注记上报）。
//
// default/const/enum 字面量数据不进入遍历；未命中改动时 Changed=false、Out 原字节不变。
func NormalizeGeminiResponseJSONSchema(raw []byte) GeminiResponseJSONSchemaNorm {
	res := GeminiResponseJSONSchemaNorm{Out: raw}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	var root any
	if err := dec.Decode(&root); err != nil || root == nil {
		return res
	}
	w := &geminiRJSNormWalk{}
	out := w.walk(root, 0)
	res.DroppedAllOf = w.droppedAllOf
	res.FoldedOneOf = w.foldedOneOf
	res.IgnoredSiblingUnion = w.ignoredSiblingUnion
	if w.droppedAllOf || w.foldedOneOf {
		if b, err := json.Marshal(out); err == nil {
			res.Out = b
			res.Changed = true
		}
	}
	return res
}

type geminiRJSNormWalk struct {
	droppedAllOf        bool
	foldedOneOf         bool
	ignoredSiblingUnion bool
}

func (w *geminiRJSNormWalk) walk(node any, depth int) any {
	if depth > 64 {
		return node
	}
	m, ok := node.(map[string]any)
	if !ok {
		return node
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	if ov, has := out["oneOf"]; has && ov != nil {
		if arr, ok := ov.([]any); ok {
			merged := make([]any, 0, len(arr))
			if ex, ok := out["anyOf"].([]any); ok {
				merged = append(merged, ex...)
			}
			merged = append(merged, arr...)
			out["anyOf"] = merged
			delete(out, "oneOf")
			w.foldedOneOf = true
		}
	}
	if _, has := out["allOf"]; has {
		delete(out, "allOf")
		w.droppedAllOf = true
	}
	if out["anyOf"] != nil && out["type"] != nil {
		w.ignoredSiblingUnion = true
	}
	for _, mk := range []string{"properties", "$defs", "definitions"} {
		if pm, ok := out[mk].(map[string]any); ok {
			nm := make(map[string]any, len(pm))
			for pk, pv := range pm {
				nm[pk] = w.walk(pv, depth+1)
			}
			out[mk] = nm
		}
	}
	if iv, ok := out["items"]; ok {
		out["items"] = w.walk(iv, depth+1)
	}
	if apv, ok := out["additionalProperties"].(map[string]any); ok {
		out["additionalProperties"] = w.walk(apv, depth+1)
	}
	for _, lk := range []string{"anyOf", "prefixItems"} {
		if arr, ok := out[lk].([]any); ok {
			na := make([]any, len(arr))
			for i, item := range arr {
				na[i] = w.walk(item, depth+1)
			}
			out[lk] = na
		}
	}
	return out
}

// GeminiToolParametersMisfit 判断工具参数 schema 是否应在支持该能力的模型上
// 走 parametersJsonSchema 原样直发而不是被 OpenAPI 清洗剥掉约束。
func GeminiToolParametersMisfit(model, raw string) bool {
	return GeminiSupportsJSONSchemaTrack(model) && geminiSchemaHasMisfit(raw, true)
}

// GeminiForceAnyTool 报告给定 Gemini tool_choice 是否会强制调用名为 toolName 的工具
// （wire mode=ANY 或指名调用的 mode=ANY+allowedFunctionNames），供 schema 槽位路由参考。
func GeminiForceAnyTool(tc *ir.ToolChoice, toolName string) bool {
	if tc == nil {
		return false
	}
	switch tc.Mode {
	case ir.ToolChoiceTool:
		return tc.Name == "" || tc.Name == toolName
	case ir.ToolChoiceAny:
		if len(tc.AllowedTools) == 0 {
			return true
		}
		for _, n := range tc.AllowedTools {
			if n == toolName {
				return true
			}
		}
	}
	return false
}

// GeminiBareRootUnion 判断 schema 根（沿本地 $ref 链解析）带 anyOf/oneOf 且链上
// 均无 properties（对齐 LiteLLM has_bare_root_union）。Gemini 在强制工具调用下对
// 该形状的 parametersJsonSchema 返回 400 invalid argument。
func GeminiBareRootUnion(raw string) bool {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var root map[string]any
	if err := dec.Decode(&root); err != nil || root == nil {
		return false
	}
	hasUnion, hasProps := false, false
	seen := map[string]bool{}
	cur := root
	for depth := 0; depth < 16 && cur != nil; depth++ {
		if _, ok := cur["anyOf"]; ok {
			hasUnion = true
		}
		if _, ok := cur["oneOf"]; ok {
			hasUnion = true
		}
		if _, ok := cur["properties"]; ok {
			hasProps = true
		}
		ref, _ := cur["$ref"].(string)
		if ref == "" || !strings.HasPrefix(ref, "#") || seen[ref] {
			break
		}
		seen[ref] = true
		cur = resolveLocalJSONPointer(root, strings.TrimPrefix(ref, "#"))
	}
	return hasUnion && !hasProps
}

func resolveLocalJSONPointer(root map[string]any, ptr string) map[string]any {
	if ptr == "" {
		return root
	}
	var cur any = root
	for _, seg := range strings.Split(strings.TrimPrefix(ptr, "/"), "/") {
		seg = strings.ReplaceAll(strings.ReplaceAll(seg, "~1", "/"), "~0", "~")
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur, ok = m[seg]
		if !ok {
			return nil
		}
	}
	m, _ := cur.(map[string]any)
	return m
}

// GeminiResponseSchemaMisfit 判断 response_format schema 是否应走 responseJsonSchema 原样直发。
func GeminiResponseSchemaMisfit(model, raw string) bool {
	return GeminiSupportsJSONSchemaTrack(model) && geminiSchemaHasMisfit(raw, false)
}

func geminiSchemaHasMisfit(raw string, isToolParam bool) bool {
	if strings.TrimSpace(raw) == "" {
		return false
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var root any
	if err := dec.Decode(&root); err != nil {
		return false
	}
	if _, isBool := root.(bool); isBool {
		// 布尔 schema 在 OpenAPI parameters 里无处安放。
		return true
	}
	obj, ok := root.(map[string]any)
	if !ok {
		return false
	}
	if isToolParam {
		if t, ok := obj["type"].(string); ok && !strings.EqualFold(t, "object") {
			return true
		}
	}
	return misfitWalk(obj, 0)
}

func misfitWalk(node any, depth int) bool {
	if depth > 64 {
		return true
	}
	if _, isBool := node.(bool); isBool {
		return true
	}
	m, ok := node.(map[string]any)
	if !ok {
		return false
	}
	for k, v := range m {
		if k == "$schema" {
			continue
		}
		if k == "additionalProperties" {
			// new-api schema.go:334 豁免布尔 additionalProperties（OpenAI strict 几乎必带
			// additionalProperties:false），不应仅因此把所有工具从清洗轨道切走；布尔 true 与
			// OpenAPI 默认允许额外属性的语义一致，剥掉也无损。
			if _, isBool := v.(bool); isBool {
				continue
			}
			// 但 additionalProperties 为子 schema（如 {"type":"string"}）时，OpenAPI 白名单
			// 不含该键，Normalize 会把整个约束连同值类型静默剥成只剩 type:OBJECT，丢掉
			// 动态键的值约束。支持原生轨的模型切到 parametersJsonSchema / responseJsonSchema
			// 原样保留（Google 官方 response_json_schema 支持列表明确含 additionalProperties）。
			return true
		}
		if !geminiOpenAPIAllowedKeys[k] {
			return true
		}
		switch k {
		case "type":
			if _, isArr := v.([]any); isArr {
				return true
			}
		case "enum":
			if arr, ok := v.([]any); ok {
				for _, item := range arr {
					if _, isStr := item.(string); !isStr {
						return true
					}
				}
			}
		case "items":
			if _, isArr := v.([]any); isArr {
				return true
			}
		}
	}
	if props, ok := m["properties"].(map[string]any); ok {
		for _, pv := range props {
			if misfitWalk(pv, depth+1) {
				return true
			}
		}
	}
	if items, ok := m["items"].(map[string]any); ok {
		if misfitWalk(items, depth+1) {
			return true
		}
	}
	for _, kw := range []string{"anyOf", "oneOf", "allOf"} {
		if arr, ok := m[kw].([]any); ok {
			for _, br := range arr {
				if misfitWalk(br, depth+1) {
					return true
				}
			}
		}
	}
	for _, defsKey := range []string{"$defs", "definitions"} {
		if defs, ok := m[defsKey].(map[string]any); ok {
			for _, dv := range defs {
				if misfitWalk(dv, depth+1) {
					return true
				}
			}
		}
	}
	return false
}
