package codec

import (
	"encoding/json"
	"regexp"
	"strings"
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

// GeminiToolParametersMisfit 判断工具参数 schema 是否应在支持该能力的模型上
// 走 parametersJsonSchema 原样直发而不是被 OpenAPI 清洗剥掉约束。
func GeminiToolParametersMisfit(model, raw string) bool {
	return GeminiSupportsJSONSchemaTrack(model) && geminiSchemaHasMisfit(raw, true)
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
		if k == "additionalProperties" || k == "$schema" {
			// new-api schema.go:334 豁免：OpenAI strict schema 几乎必带 additionalProperties，
			// 不应仅因此把所有工具从清洗轨道切走。
			continue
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
