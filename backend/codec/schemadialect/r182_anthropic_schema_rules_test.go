package schemadialect

import (
	"encoding/json"
	"strings"
	"testing"
)

func r182FindDesc(m map[string]any) string {
	s, _ := m["description"].(string)
	return s
}

func TestR182SanitizeRemovesNonstandardAndPositionalKeywords(t *testing.T) {
	raw := `{"type":"object","nullable":false,"x-order":3,"x-foo":"bar","properties":{"s":{"type":"string","nullable":true},"obj":{"type":"object","example":{"k":"v"},"ge":1,"gt":0,"le":9,"lt":10,"multiple_of":2,"max_digits":3,"decimal_places":1},"u":{"type":"string","example":"abc"},"u2":{"anyOf":[{"type":"string"}],"example":"abc"}},"const":"keep-const","title":"keep-title","examples":["keep-examples"]}`
	res := SanitizeAnthropicSchema([]byte(raw))
	if !res.Changed || !res.Relaxed {
		t.Fatalf("expected changed+relaxed, got %+v", res)
	}
	var m map[string]any
	if err := json.Unmarshal(res.Out, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"nullable", "x-order", "x-foo"} {
		if _, has := m[k]; has {
			t.Errorf("root nonstandard key %s not removed: %v", k, m)
		}
	}
	if m["const"] != "keep-const" || m["title"] != "keep-title" || m["examples"] == nil {
		t.Errorf("standard metadata keys must be preserved: %v", m)
	}
	if !strings.Contains(r182FindDesc(m), "nullable") || !strings.Contains(r182FindDesc(m), "x-order") {
		t.Errorf("root description missing nonstandard notes: %q", r182FindDesc(m))
	}
	props := m["properties"].(map[string]any)
	s := props["s"].(map[string]any)
	if _, has := s["nullable"]; has {
		t.Errorf("nested nullable not removed: %v", s)
	}
	obj := props["obj"].(map[string]any)
	for _, k := range []string{"example", "ge", "gt", "le", "lt", "multiple_of", "max_digits", "decimal_places"} {
		if _, has := obj[k]; has {
			t.Errorf("object positional key %s not removed: %v", k, obj)
		}
	}
	u2 := props["u2"].(map[string]any)
	if _, has := u2["example"]; has {
		t.Errorf("anyOf sibling example not removed: %v", u2)
	}
	// 非 object、无 anyOf 的普通字符串节点上的 example 不在 400 位置，可保留
	u := props["u"].(map[string]any)
	if _, has := u["example"]; !has {
		t.Errorf("non-object non-anyOf example should be preserved: %v", u)
	}
}

func TestR182SanitizeRemovesBackrefAndWordBoundaryPatterns(t *testing.T) {
	raw := `{"type":"object","properties":{"a":{"type":"string","pattern":"\\bword\\b"},"b":{"type":"string","pattern":"(a)\\1"},"c":{"type":"string","pattern":"(x)\\2"},"d":{"type":"string","pattern":"\\\\b"},"e":{"type":"string","pattern":"a+b"}}}`
	res := SanitizeAnthropicSchema([]byte(raw))
	var m map[string]any
	json.Unmarshal(res.Out, &m)
	props := m["properties"].(map[string]any)
	for _, k := range []string{"a", "b", "c"} {
		p := props[k].(map[string]any)
		if _, has := p["pattern"]; has {
			t.Errorf("unsupported pattern %s must move to description: %v", k, p)
		}
		if !strings.Contains(r182FindDesc(p), "pattern") {
			t.Errorf("pattern note missing in description of %s: %v", k, p)
		}
	}
	for _, k := range []string{"d", "e"} {
		if _, has := props[k].(map[string]any)["pattern"]; !has {
			t.Errorf("supported/escaped pattern %s must stay: %v", k, props[k])
		}
	}
	if !res.Relaxed {
		t.Errorf("expected Relaxed=true for pattern relaxation")
	}
}

func TestR182UnfitReasonNewRules(t *testing.T) {
	fit := []string{
		`{"type":"object","properties":{"k":{"anyOf":[{"type":"string"},{"type":"integer"}]}}}`,
		`{"allOf":[{"$ref":"#/$defs/A"}],"$defs":{"A":{"type":"object"}}}`,
		`{"type":"object","properties":{"e":{"type":"string","enum":["a","b"]}}}`,
	}
	for _, raw := range fit {
		if r := AnthropicStrictUnfitReason([]byte(raw)); r != "" {
			t.Errorf("expected fit for %s, got %s", raw, r)
		}
	}
	unfit := []string{
		`{"type":"object","anyOf":[{"type":"string"}]}`,
		`{"anyOf":[{"type":"string"}],"properties":{"a":{"type":"string"}}}`,
		`{"type":"string","oneOf":[{"type":"string"}]}`,
		`{"allOf":[{"$ref":"#/$defs/B"},{"type":"object"}],"$defs":{"B":{"type":"object","properties":{"b":{"type":"string"}}}}}`,
		`{"allOf":[{"anyOf":[{"type":"string"},{"type":"integer"}]},{"type":"string"}]}`,
		`{"allOf":[{"type":"string"},{"type":"number"}]}`,
		`{"type":"object","properties":{"v":{"enum":[{"a":1},{"a":2}]}}}`,
		`{"type":"array","enum":[["a"],["b"]]}`,
	}
	for _, raw := range unfit {
		if r := AnthropicStrictUnfitReason([]byte(raw)); r == "" {
			t.Errorf("expected unfit for %s", raw)
		}
	}
}
