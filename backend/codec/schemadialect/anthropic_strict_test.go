package schemadialect

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSanitizeAnthropicSchemaRules(t *testing.T) {
	raw := `{
		"type":"object",
		"oneOf":[{"type":"object","properties":{"x":{"type":"string","minLength":3}}}],
		"anyOf":[{"type":"object","properties":{"y":{"type":"integer","minimum":2}}}],
		"properties":{
			"tags":{"type":"array","items":{"type":"string"},"minItems":1,"maxItems":4,"uniqueItems":false},
			"u":{"type":"string","format":"uuid"},
			"f":{"type":"string","format":"regex"},
			"c":{"type":"string","enum":["a","b"]},
			"e":{"type":"integer","enum":["a",5]},
			"d":{"type":"string","default":"minimum: not a keyword"}
		},
		"$defs":{"Item":{"type":"object","properties":{"n":{"type":"number","maximum":10}}}},
		"items":{"$ref":"/$defs/Item"}
	}`
	// root items on object is kept; $defs Item sanitized. Parse output.
	res := SanitizeAnthropicSchema([]byte(raw))
	if !res.Changed || !res.Relaxed {
		t.Fatalf("expected changed+relaxed, got %+v", res)
	}
	var m map[string]any
	if err := json.Unmarshal(res.Out, &m); err != nil {
		t.Fatal(err)
	}
	if _, has := m["oneOf"]; has {
		t.Fatalf("oneOf must be removed: %v", m)
	}
	if m["additionalProperties"] != false {
		t.Fatalf("object additionalProperties must be false: %v", m)
	}
	anyOf := m["anyOf"].([]any)
	if len(anyOf) != 2 {
		t.Fatalf("expected merged anyOf length 2 (anyOf+oneOf), got %d", len(anyOf))
	}
	props := m["properties"].(map[string]any)
	tags := props["tags"].(map[string]any)
	if tags["minItems"] == nil || tags["maxItems"] != nil || tags["uniqueItems"] != nil {
		t.Fatalf("minItems:1 must stay while maxItems/uniqueItems removed: %v", tags)
	}
	if _, ok := tags["description"].(string); !ok || !strings.Contains(tags["description"].(string), "maximum number of items: 4") {
		t.Fatalf("maxItems note must be in description: %v", tags)
	}
	if _, has := props["u"].(map[string]any)["format"]; !has {
		t.Fatal("whitelisted uuid format must stay")
	}
	fDesc, _ := props["f"].(map[string]any)["description"].(string)
	if props["f"].(map[string]any)["format"] != nil || !strings.Contains(fDesc, "format: regex") {
		t.Fatalf("non-whitelist format must move to description: %v", props["f"])
	}
	// enum 全 string 与 type:string 不冲突 → type 保留
	if props["c"].(map[string]any)["type"] != "string" {
		t.Fatalf("matching enum type must be kept: %v", props["c"])
	}
	if props["e"].(map[string]any)["type"] != nil {
		t.Fatalf("conflicting enum type must be dropped: %v", props["e"])
	}
	// default 数据不进入 schema 关键字清洗，也不触发语法指标。
	if props["d"].(map[string]any)["default"] != "minimum: not a keyword" {
		t.Fatalf("default data must not be modified: %v", props["d"])
	}
	defItem := m["$defs"].(map[string]any)["Item"].(map[string]any)
	if defItem["additionalProperties"] != false {
		t.Fatalf("$defs body object must also be closed: %v", defItem)
	}
	if strings.Contains(defItem["properties"].(map[string]any)["n"].(map[string]any)["description"].(string), "maximum value: 10") == false {
		t.Fatalf("$defs constraint note missing: %v", defItem)
	}
	ref := m["items"].(map[string]any)["$ref"]
	if ref != "#/$defs/Item" {
		t.Fatalf("$ref missing # prefix must be fixed, got %v", ref)
	}
}

func TestSanitizeAnthropicUnchangedSchemaByteStable(t *testing.T) {
	raw := `{"additionalProperties":false,"properties":{"a":{"type":"string"}},"required":["a"],"type":"object"}`
	res := SanitizeAnthropicSchema([]byte(raw))
	if res.Changed || string(res.Out) != raw {
		t.Fatalf("clean strict schema must pass byte-identical: %+v", res)
	}
}

func TestAnthropicStrictUnfitReasons(t *testing.T) {
	fit := []string{
		`{"type":"object"}`,
		`{"type":"object","properties":{"a":{"type":"string","format":"email"}}}`,
		`{"type":"object","$defs":{"A":{"type":"string"}},"properties":{"a":{"$ref":"#/$defs/A"}}}`,
	}
	for _, raw := range fit {
		if r := AnthropicStrictUnfitReason([]byte(raw)); r != "" {
			t.Errorf("expected fit for %s, got %s", raw, r)
		}
	}
	unfit := []string{
		`{"type":"object","additionalProperties":true}`,
		`{"type":"object","patternProperties":{"^x":{"type":"string"}}}`,
		`{"type":"object","properties":{"s":{"type":"string","pattern":"a(?=b)"}}}`,
		`{"type":"object","properties":{"s":{"type":"string","format":"uri-reference"}}}`,
		`{"type":"object","properties":{"a":{"$ref":"#/$defs/A"}},"$defs":{"A":{"$ref":"#/$defs/B"},"B":{"$ref":"#/$defs/A"}}}`,
		`{"type":"object","properties":{"a":{"$ref":"https://example.com/x.json"}}}`,
	}
	for _, raw := range unfit {
		if r := AnthropicStrictUnfitReason([]byte(raw)); r == "" {
			t.Errorf("expected unfit for %s", raw)
		}
	}
	// 25 个可选属性 > 24
	props := map[string]any{}
	for i := 0; i < 25; i++ {
		props[strings.Repeat("a", 1)+string(rune('a'+i%26))+string(rune('a'+i/26))] = map[string]any{"type": "string"}
	}
	b, _ := json.Marshal(map[string]any{"type": "object", "properties": props})
	if AnthropicStrictUnfitReason(b) == "" {
		t.Fatal("25 optional properties must exceed per-schema optional budget")
	}
}

func TestAnthropicGrammarMetricsFormula(t *testing.T) {
	raw := `{"type":"object","properties":{"a":{"type":"string"},"b":{"anyOf":[{"type":"string"},{"type":"integer"}]},"c":{"type":"number"}},"required":["a"]}`
	m := AnthropicSchemaMetricsOf([]byte(raw))
	// optional=2 (b,c) → branches = (1<<2)*(3-2+1) = 8；union=1（b 的 anyOf）
	if m.Optional != 2 || m.Branches != 8 || m.Union != 1 {
		t.Fatalf("unexpected metrics: %+v", m)
	}
}
