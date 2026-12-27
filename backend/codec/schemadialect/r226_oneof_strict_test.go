package schemadialect

import (
	"bytes"
	"encoding/json"
	"testing"
)

func assertR226NoOneOfAnywhere(t *testing.T, v any, path string) {
	t.Helper()
	switch x := v.(type) {
	case map[string]any:
		if _, ok := x["oneOf"]; ok {
			t.Errorf("oneOf still present at %s: %v", path, x)
		}
		for k, val := range x {
			assertR226NoOneOfAnywhere(t, val, path+"/"+k)
		}
	case []any:
		for i, val := range x {
			assertR226NoOneOfAnywhere(t, val, path)
			_ = i
		}
	}
}

func TestR226StrictOpenAIOneOfConvertedEverywhere(t *testing.T) {
	raw := []byte(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"kind":{"type":"string"},
			"choice":{
				"oneOf":[
					{"type":"object","properties":{"a":{"type":"string"}},"required":["a"],"additionalProperties":false},
					{"type":"object","properties":{"b":{"type":"integer"}},"required":["b"],"additionalProperties":false}
				]
			},
			"optChoice":{
				"oneOf":[
					{"type":"string"},
					{"type":"integer"}
				]
			},
			"arr":{
				"type":"array",
				"items":{"oneOf":[{"type":"string"},{"type":"boolean"}]}
			},
			"both":{
				"anyOf":[{"type":"number"}],
				"oneOf":[{"type":"string"}]
			}
		},
		"required":["kind","choice","arr","both"],
		"$defs":{
			"u":{"oneOf":[{"type":"object","properties":{"x":{"type":"string"}},"required":["x"],"additionalProperties":false},{"type":"null"}]}
		}
	}`)
	res, err := StrictOpenAI(raw)
	if err != nil {
		t.Fatalf("StrictOpenAI err: %v", err)
	}
	if !res.Changed {
		t.Fatalf("expected Changed=true for schema containing oneOf")
	}
	var m map[string]any
	if err := json.Unmarshal(res.Out, &m); err != nil {
		t.Fatal(err)
	}
	assertR226NoOneOfAnywhere(t, m, "$")

	props := m["properties"].(map[string]any)
	ch := props["choice"].(map[string]any)
	anyOf, ok := ch["anyOf"].([]any)
	if !ok || len(anyOf) != 2 {
		t.Fatalf("choice should become 2-branch anyOf, got %v", ch)
	}

	// Optional property oneOf must still allow null after widening.
	opt := props["optChoice"].(map[string]any)
	b, _ := json.Marshal(opt)
	var allowsNull func(v any) bool
	allowsNull = func(v any) bool {
		switch n := v.(type) {
		case map[string]any:
			if n["type"] == "null" {
				return true
			}
			for _, vv := range n {
				if allowsNull(vv) {
					return true
				}
			}
		case []any:
			for _, vv := range n {
				if allowsNull(vv) {
					return true
				}
			}
		}
		return false
	}
	if !allowsNull(opt) {
		t.Errorf("optional oneOf property lost null branch: %s", b)
	}

	// Existing anyOf branches stay first, oneOf branches appended.
	both := props["both"].(map[string]any)
	bothList := both["anyOf"].([]any)
	if len(bothList) != 2 || bothList[0].(map[string]any)["type"] != "number" || bothList[1].(map[string]any)["type"] != "string" {
		t.Fatalf("anyOf+oneOf merge order wrong: %v", both)
	}

	defU := m["$defs"].(map[string]any)["u"].(map[string]any)
	if _, has := defU["oneOf"]; has {
		t.Fatalf("$defs oneOf not converted: %v", defU)
	}
}

func TestR226StrictOpenAIOneOfBranchesNormalized(t *testing.T) {
	raw := []byte(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"u":{
				"oneOf":[
					{"type":"object","properties":{"x":{"type":"string","default":null}}},
					{"type":"object","properties":{"y":{"type":"integer"}}}
				]
			}
		},
		"required":["u"]
	}`)
	res, err := StrictOpenAI(raw)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(res.Out, &m); err != nil {
		t.Fatal(err)
	}
	uNode, _ := m["properties"].(map[string]any)["u"].(map[string]any)
	branches, ok := uNode["anyOf"].([]any)
	if !ok || len(branches) != 2 {
		t.Fatalf("want 2 branches, got %v", branches)
	}
	b0 := branches[0].(map[string]any)
	if b0["additionalProperties"] != false {
		t.Errorf("branch additionalProperties=%v want false", b0["additionalProperties"])
	}
	req0, ok := b0["required"].([]any)
	if !ok || len(req0) != 1 || req0[0] != "x" {
		t.Errorf("branch required=%v want [x]", b0["required"])
	}
	if _, has := b0["properties"].(map[string]any)["x"].(map[string]any)["default"]; has {
		t.Errorf("branch default:null not stripped: %v", b0)
	}
}

// Positive controls: must pass before and after the fix.

func TestR226StrictOpenAIPositiveControlAnyOfPassthrough(t *testing.T) {
	raw := []byte(`{"additionalProperties":false,"anyOf":[{"type":"string"},{"type":"integer"}],"type":"object"}`)
	// Root type:object with anyOf and no properties is already compliant.
	raw = []byte(`{"additionalProperties":false,"properties":{"u":{"anyOf":[{"type":"string"},{"type":"integer"}]}},"required":["u"],"type":"object"}`)
	res, err := StrictOpenAI(raw)
	if err != nil {
		t.Fatal(err)
	}
	if res.Changed || !bytes.Equal(res.Out, raw) {
		t.Fatalf("compliant anyOf schema must pass through unchanged, got changed=%v out=%s", res.Changed, res.Out)
	}
}

func TestR226StrictOpenAIPositiveControlOneOfCountPreserved(t *testing.T) {
	raw := []byte(`{"additionalProperties":false,"properties":{"u":{"anyOf":[{"type":"string"},{"type":"null"}]}},"required":["u"],"type":"object"}`)
	res, err := StrictOpenAI(raw)
	if err != nil || res.Changed {
		t.Fatalf("already nullable anyOf must be unchanged: %+v err=%v", res, err)
	}
}
