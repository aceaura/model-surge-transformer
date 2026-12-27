package schemadialect

import (
	"bytes"
	"testing"
)

func TestFlattenRootNoCompositionPassthrough(t *testing.T) {
	raw := []byte(`{"type":"object","properties":{"a":{"type":"string"}}}`)
	out, changed, err := FlattenRootComposition(raw)
	if err != nil || changed || !bytes.Equal(out, raw) {
		t.Fatalf("expected byte-identical passthrough, got changed=%v err=%v out=%s", changed, err, out)
	}
}

func TestFlattenRootAnyOfPropertiesUnionRequiredIntersect(t *testing.T) {
	raw := []byte(`{
		"description":"root desc",
		"oneOf":[
			{"type":"object","properties":{"a":{"type":"string"},"shared":{"type":"string"}},"required":["a","shared"]},
			{"type":"object","properties":{"b":{"type":"integer"},"shared":{"type":"integer"}},"required":["b","shared"]}
		]
	}`)
	out, changed, err := FlattenRootComposition(raw)
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	m := decodeMap(t, out)
	if m["type"] != "object" || m["description"] != "root desc" {
		t.Errorf("root keys wrong: %v", m)
	}
	if _, has := m["oneOf"]; has {
		t.Errorf("oneOf leaked: %v", m)
	}
	props := m["properties"].(map[string]any)
	if _, has := props["a"]; !has {
		t.Errorf("missing a: %v", props)
	}
	if _, has := props["b"]; !has {
		t.Errorf("missing b: %v", props)
	}
	shared := props["shared"].(map[string]any)
	if len(shared["anyOf"].([]any)) != 2 {
		t.Errorf("conflicting shared not wrapped in anyOf: %v", shared)
	}
	req := m["required"].([]any)
	if len(req) != 1 || req[0] != "shared" {
		t.Errorf("required=%v want [shared] (intersection of [a shared] and [b shared])", req)
	}
}

func TestFlattenRootAllOfRequiredUnionAndRef(t *testing.T) {
	raw := []byte(`{
		"$defs":{
			"Base":{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}
		},
		"allOf":[
			{"$ref":"#/$defs/Base","description":"base ref"},
			{"type":"object","properties":{"age":{"type":"integer"}},"required":["age"],"additionalProperties":false}
		]
	}`)
	out, changed, err := FlattenRootComposition(raw)
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	m := decodeMap(t, out)
	props := m["properties"].(map[string]any)
	if _, ok := props["id"]; !ok {
		t.Fatalf("allOf $ref branch props lost: %v", props)
	}
	if _, ok := props["age"]; !ok {
		t.Fatalf("allOf inline branch props lost: %v", props)
	}
	// allOf 成员合并到唯一展开分支：任一分支 disallow additionalProperties 即整条组合 disallow，
	// 所有最终分支都 false -> 根保留 false。
	if m["additionalProperties"] != false {
		t.Errorf("additionalProperties should be false when all expanded branches disallow: %v", m)
	}
	req := m["required"].([]any)
	if len(req) != 2 {
		t.Errorf("allOf required union want 2 (age,id), got %v", req)
	}
}

func TestFlattenRootRequiredIntersectionOnlyCommon(t *testing.T) {
	raw := []byte(`{"anyOf":[
		{"properties":{"x":{"type":"string"},"y":{"type":"string"}},"required":["x","y"]},
		{"properties":{"x":{"type":"string"},"z":{"type":"string"}},"required":["x","z"]}
	]}`)
	out, changed, err := FlattenRootComposition(raw)
	if err != nil || !changed {
		t.Fatal(err)
	}
	m := decodeMap(t, out)
	req := m["required"].([]any)
	if len(req) != 1 || req[0] != "x" {
		t.Errorf("required=%v want [x]", req)
	}
}
