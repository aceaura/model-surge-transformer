package schemadialect

import (
	"encoding/json"
	"testing"
)

func TestW13IsOpenAIRejectedRegexPythonSyntax(t *testing.T) {
	mustReject := []string{
		"[",
		"[abc",
		"(unclosed",
		"a)b",
		"abc\\",
		`\k<foo>`,
		`\k`,
		`a(?i)b`,
		`a(?im)b`,
		`a(?-i)b`,
		`(?-i)`,
		`(?i-m)`,
		`(?#unclosed`,
		"abc(?",
		"[]",
		"[^]",
		`\p{Cc}`,
		`(?=x)`,
		`(?<!x)`,
		`(?<name>x)`,
	}
	for _, p := range mustReject {
		if !isOpenAIRejectedRegex(p) {
			t.Errorf("isOpenAIRejectedRegex(%q) = false, want true (Python re rejects this)", p)
		}
	}

	mustKeep := []string{
		`^[a-z]+$`,
		`(?i)^abc$`,
		`(?a)(?i)x`,
		`(?# ( [ )abc`,
		`(?P<name>[a-z]+)`,
		`(?:abc)`,
		`[]]`,
		`[^]]`,
		`[(]`,
		`(?P<x>a)(?P=x)`,
		`\\p{Cc}`,
		`x(?i:abc)`,
		`[\]]`,
		`a(?-i:bc)d`,
	}
	for _, p := range mustKeep {
		if isOpenAIRejectedRegex(p) {
			t.Errorf("isOpenAIRejectedRegex(%q) = true, want false (Python re accepts this)", p)
		}
	}
}

func TestW13SanitizeOpenAIToolSchemaDropsPythonInvalidPatterns(t *testing.T) {
	badPatterns := map[string]string{
		"p_midflag":  "a(?i)b",
		"p_unclosed": "[",
		"p_paren":    "(unclosed",
		"p_lonepar":  "a)b",
		"p_backsl":   "abc\\",
		"p_jsk":      `\k<foo>`,
	}
	goodPatterns := map[string]string{
		"k_flag":    `(?i)^abc$`,
		"k_cls1":    `[]]`,
		"k_cls2":    `[(]`,
		"k_comment": `(?# ( [ )abc`,
		"k_named":   `(?P<x>a)(?P=x)`,
	}
	props := map[string]any{}
	for k, v := range badPatterns {
		props[k] = map[string]any{"type": "string", "pattern": v}
	}
	for k, v := range goodPatterns {
		props[k] = map[string]any{"type": "string", "pattern": v}
	}
	schema := map[string]any{
		"type":                 "object",
		"properties":           props,
		"patternProperties":    map[string]any{"a(?i)b": map[string]any{"type": "string"}, "^[a-z]+$": map[string]any{"type": "string"}},
		"additionalProperties": false,
	}
	raw, _ := json.Marshal(schema)
	res, err := SanitizeOpenAIToolSchema(raw)
	if err != nil {
		t.Fatalf("SanitizeOpenAIToolSchema: %v", err)
	}
	if !res.Changed {
		t.Fatal("expected schema sanitizer to change schema")
	}
	var out map[string]any
	if err := json.Unmarshal(res.Out, &out); err != nil {
		t.Fatal(err)
	}
	outProps := out["properties"].(map[string]any)
	for k := range badPatterns {
		if _, ok := outProps[k].(map[string]any)["pattern"]; ok {
			t.Errorf("bad pattern %s=%q survived sanitizer: %v", k, badPatterns[k], outProps[k])
		}
	}
	for k, v := range goodPatterns {
		got, _ := outProps[k].(map[string]any)["pattern"].(string)
		if got != v {
			t.Errorf("good pattern %s changed/lost: got %q want %q", k, got, v)
		}
	}
	pp := out["patternProperties"].(map[string]any)
	if _, ok := pp["a(?i)b"]; ok {
		t.Errorf("bad patternProperties key 'a(?i)b' survived: %v", pp)
	}
	if _, ok := pp["^[a-z]+$"]; !ok {
		t.Errorf("good patternProperties key '^[a-z]+$' was lost: %v", pp)
	}
	wantDropped := len(badPatterns) + 1
	if res.DroppedRegex != wantDropped {
		t.Errorf("DroppedRegex = %d, want %d", res.DroppedRegex, wantDropped)
	}
}
