package schemadialect

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestR56AnthropicRefSiblingKeysPrunedAndDefsKept(t *testing.T) {
	in := `{
		"type":"object",
		"properties":{
			"ref":{"$ref":"/$defs/Item","description":"item ref","type":"string","minLength":4,"anyOf":[{"type":"string"}]},
			"selfRoot":{"$ref":"#/$defs/Node","$defs":{"Node":{"type":"string","pattern":"(?=a)x"}},"minLength":2}
		},
		"$defs":{"Item":{"type":"object","properties":{"v":{"type":"string","pattern":"(?=abc)[a-z]+"}},"required":["v"]}}
	}`
	res := SanitizeAnthropicSchema([]byte(in))
	if !res.Changed || !res.Relaxed {
		t.Fatalf("expected changed+relaxed, got %+v", res)
	}
	var m map[string]any
	if err := json.Unmarshal(res.Out, &m); err != nil {
		t.Fatal(err)
	}
	props := m["properties"].(map[string]any)
	ref := props["ref"].(map[string]any)
	if ref["$ref"] != "#/$defs/Item" {
		t.Fatalf("$ref 未规范化补 #: %v", ref)
	}
	for _, bad := range []string{"type", "minLength", "anyOf", "additionalProperties"} {
		if _, ok := ref[bad]; ok {
			t.Fatalf("$ref 兄弟键 %s 未剔除: %v", bad, ref)
		}
	}
	desc, _ := ref["description"].(string)
	if !strings.HasPrefix(desc, "item ref") || !strings.Contains(desc, "minLength") || !strings.Contains(desc, "type") {
		t.Fatalf("description 未保留原文或未列出剔除兄弟键: %q", desc)
	}
	// 根 $defs 里的 pattern lookaround 也应被移入 description。
	itemV := m["$defs"].(map[string]any)["Item"].(map[string]any)["properties"].(map[string]any)["v"].(map[string]any)
	if _, ok := itemV["pattern"]; ok {
		t.Fatalf("$defs 内 lookaround pattern 未移除: %v", itemV)
	}
	// 带 $defs 的 $ref 节点：保留清洗后的 $defs，不丢自包含引用定义。
	selfRoot := props["selfRoot"].(map[string]any)
	if selfRoot["$ref"] != "#/$defs/Node" {
		t.Fatalf("selfRoot $ref 不符: %v", selfRoot)
	}
	defsOnRef, ok := selfRoot["$defs"].(map[string]any)
	if !ok || defsOnRef["Node"] == nil {
		t.Fatalf("selfRoot 上的 $defs 被误删: %v", selfRoot)
	}
	nodeDef := defsOnRef["Node"].(map[string]any)
	if _, ok := nodeDef["pattern"]; ok || !strings.Contains(nodeDef["description"].(string), "lookaround") {
		t.Fatalf("selfRoot.$defs.Node lookaround 未移入 description: %v", nodeDef)
	}
	if _, ok := selfRoot["minLength"]; ok {
		t.Fatalf("selfRoot 的 minLength 未剔除: %v", selfRoot)
	}

	// 幂等性：再清洗一次字节不变。
	again := SanitizeAnthropicSchema(res.Out)
	if again.Changed {
		t.Fatalf("二次清洗不应再改变字节: %s -> %s", res.Out, again.Out)
	}
}

func TestR56AnthropicRefOnlyUnchangedAndPatternKeep(t *testing.T) {
	// 纯 $ref + 合法非 lookaround pattern 不受多余扰动（纯 $ref 不加兄弟键）。
	in := `{"$defs":{"A":{"pattern":"^[a-z]+$","type":"string"}},"$ref":"#/$defs/A"}`
	res := SanitizeAnthropicSchema([]byte(in))
	if res.Changed {
		t.Fatalf("纯 $ref 与合法 pattern 不应改动: %s", res.Out)
	}
	// lookaround pattern 在非 $ref 字符串节点移入 description。
	in2 := `{"type":"string","pattern":"(?<=ab)c"}`
	res2 := SanitizeAnthropicSchema([]byte(in2))
	var m map[string]any
	_ = json.Unmarshal(res2.Out, &m)
	if _, ok := m["pattern"]; ok || m["description"] == nil || m["type"] != "string" {
		t.Fatalf("lookaround pattern 清洗不符: %s", res2.Out)
	}
}
