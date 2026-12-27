package schemadialect

import (
	"bytes"
	"testing"
)

func TestStrictOpenAIAlreadyCompliantPassthrough(t *testing.T) {
	raw := []byte(`{"additionalProperties":false,"properties":{"a":{"type":"string"}},"required":["a"],"type":"object"}`)
	res, err := StrictOpenAI(raw)
	if err != nil {
		t.Fatal(err)
	}
	if res.Changed || res.NarrowedAdditionalProps || res.Truncated {
		t.Fatalf("expected unchanged, got %+v", res)
	}
	if !bytes.Equal(res.Out, raw) {
		t.Fatalf("expected byte-identical passthrough, got %s", res.Out)
	}
}

func TestStrictOpenAIWidensOptionalAndCleans(t *testing.T) {
	raw := []byte(`{
		"type":"object",
		"additionalProperties":true,
		"properties":{
			"req":{"type":"string","default":null},
			"opt":{"type":"string","default":"keep"},
			"optArr":{"type":"array","items":{"type":"integer"}},
			"optUnion":{"anyOf":[{"type":"integer"},{"type":"null"}]}
		},
		"required":["req"]
	}`)
	res, err := StrictOpenAI(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed || !res.NarrowedAdditionalProps {
		t.Fatalf("expected changed + narrowedAddProps, got %+v", res)
	}
	m := decodeMap(t, res.Out)
	if m["additionalProperties"] != false {
		t.Errorf("additionalProperties=%v want false", m["additionalProperties"])
	}
	props := m["properties"].(map[string]any)
	reqList := m["required"].([]any)
	if len(reqList) != 4 {
		t.Fatalf("required=%v want 4 keys", reqList)
	}
	// req 原本就必填，类型保持 string；default:null 被剔除
	rp := props["req"].(map[string]any)
	if rp["type"] != "string" {
		t.Errorf("req type widened unexpectedly: %v", rp)
	}
	if _, has := rp["default"]; has {
		t.Errorf("default:null not stripped: %v", rp)
	}
	// opt 原本可选 -> 补宽成 ["string","null"] 且非 null default 保留
	op := props["opt"].(map[string]any)
	types := op["type"].([]any)
	if len(types) != 2 || types[0] != "string" || types[1] != "null" {
		t.Errorf("opt type=%v want [string null]", types)
	}
	if op["default"] != "keep" {
		t.Errorf("non-null default dropped: %v", op)
	}
	// optArr -> ["array","null"]
	oa := props["optArr"].(map[string]any)
	if len(oa["type"].([]any)) != 2 {
		t.Errorf("optArr type=%v", oa["type"])
	}
	// optUnion 已有 null 分支 -> anyOf 长度不翻倍
	ou := props["optUnion"].(map[string]any)
	if len(ou["anyOf"].([]any)) != 2 {
		t.Errorf("optUnion anyOf=%v should keep 2 branches", ou["anyOf"])
	}
}

func TestStrictOpenAIAllOfAndRefInline(t *testing.T) {
	raw := []byte(`{
		"type":"object",
		"$defs":{
			"Point":{"type":"object","properties":{"x":{"type":"number"},"y":{"type":"number"}}},
			"Loop":{"type":"object","properties":{"next":{"$ref":"#/$defs/Loop","description":"self"}}}
		},
		"properties":{
			"pt":{"allOf":[{"type":"object","properties":{"z":{"type":"integer"}}}]},
			"named":{"$ref":"#/$defs/Point","description":"point desc"}
		},
		"required":["pt","named"]
	}`)
	res, err := StrictOpenAI(raw)
	if err != nil {
		t.Fatal(err)
	}
	m := decodeMap(t, res.Out)
	props := m["properties"].(map[string]any)
	pt := props["pt"].(map[string]any)
	if _, has := pt["allOf"]; has {
		t.Errorf("single allOf not unwrapped: %v", pt)
	}
	if pt["type"] != "object" || pt["additionalProperties"] != false || pt["required"] == nil {
		t.Errorf("unwrapped allOf object not strict-shaped: %v", pt)
	}
	named := props["named"].(map[string]any)
	if _, has := named["$ref"]; has {
		t.Errorf("$ref with sibling not inlined: %v", named)
	}
	if named["description"] != "point desc" {
		t.Errorf("sibling description lost: %v", named)
	}
	if named["additionalProperties"] != false {
		t.Errorf("inlined object missing additionalProperties:false: %v", named)
	}
	// 自引用环不应死循环，且保持终止
	defs := m["$defs"].(map[string]any)
	_ = defs
}
