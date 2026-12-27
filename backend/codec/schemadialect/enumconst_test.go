package schemadialect

import (
	"encoding/json"
	"strings"
	"testing"
)

func geminiDialectForTest() Dialect {
	return Dialect{
		Allow: []string{
			"anyOf", "default", "description", "enum", "example", "format",
			"items", "maxProperties", "maximum", "minProperties", "minimum",
			"nullable", "pattern", "properties", "propertyOrdering",
			"required", "type",
		},
		StringEnumOnly:    true,
		PinConst:          true,
		UppercaseType:     true,
		CollapseUnionType: true,
	}
}

// TestBooleanEnumDroppedNotStringified 覆盖 R7-B3：boolean/number enum 不能
// 变成 type=BOOLEAN/NUMBER + 字符串 enum，必须整条删 enum 并保留正确 type。
func TestBooleanEnumDroppedNotStringified(t *testing.T) {
	raw := `{"type":"object","properties":{"b":{"type":"boolean","enum":[true,false]},"n":{"type":"number","enum":[1.5,2.5]},"s":{"type":"string","enum":["a","b"]},"i":{"type":"integer","enum":[1,2]}}}`
	res, err := Normalize([]byte(raw), geminiDialectForTest())
	if err != nil {
		t.Fatal(err)
	}
	s := string(res.Out)
	if strings.Contains(s, `"enum":["true","false"]`) || strings.Contains(s, `"enum":["1.5","2.5"]`) {
		t.Fatalf("非字符串类型的字符串枚举未清除: %s", s)
	}
	var root map[string]any
	if err := json.Unmarshal(res.Out, &root); err != nil {
		t.Fatal(err)
	}
	props := root["properties"].(map[string]any)
	b := props["b"].(map[string]any)
	if b["type"] != "BOOLEAN" {
		t.Errorf("b.type=%v, want BOOLEAN", b["type"])
	}
	if _, ok := b["enum"]; ok {
		t.Errorf("b.enum 应删除: %v", b)
	}
	n := props["n"].(map[string]any)
	if _, ok := n["enum"]; ok {
		t.Errorf("n.enum 应删除: %v", n)
	}
	i := props["i"].(map[string]any)
	if got := i["enum"].([]any); len(got) != 2 || got[0] != "1" {
		t.Errorf("integer enum 仍应转字符串保留: %v", i["enum"])
	}
	// DroppedKeys 只记真丢掉的 enum，integer/string enum 保留不误报
	if len(res.DroppedKeys) != 1 || res.DroppedKeys[0] != "enum" {
		t.Errorf("DroppedKeys=%v, want [enum]", res.DroppedKeys)
	}
}

// TestIntegerEnumMixedMembersDropped 整型枚举混入非整数成员时整条删除而非留半截。
func TestIntegerEnumMixedMembersDropped(t *testing.T) {
	res, err := Normalize([]byte(`{"type":"integer","enum":[1,true]}`), geminiDialectForTest())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(res.Out), `"enum"`) {
		t.Errorf("混入非整数成员的 integer enum 未整条删: %s", string(res.Out))
	}
}

// TestConstPinnedAsEnum 标量 const 在白名单前转单值 enum 保留约束，不记丢失。
func TestConstPinnedAsEnum(t *testing.T) {
	for _, tc := range []struct {
		in       string
		wantEnum string
	}{
		{`{"type":"string","const":"fixed"}`, `["fixed"]`},
		{`{"type":"integer","const":7}`, `["7"]`},
		{`{"const":"k"}`, `["k"]`},
	} {
		res, err := Normalize([]byte(tc.in), geminiDialectForTest())
		if err != nil {
			t.Fatal(err)
		}
		s := string(res.Out)
		if strings.Contains(s, `"const"`) || !strings.Contains(s, `"enum":`+tc.wantEnum) {
			t.Errorf("in=%s out=%s 未把 const 固化为 %s", tc.in, s, tc.wantEnum)
		}
		if len(res.DroppedKeys) != 0 {
			t.Errorf("const 成功固化不应报 DroppedKeys: %v", res.DroppedKeys)
		}
	}

	// 已有 enum 时 const 不覆盖 enum，const 本身被剔除记 loss
	res, err := Normalize([]byte(`{"type":"string","enum":["a","b"],"const":"c"}`), geminiDialectForTest())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(res.Out), `"enum":["a","b"]`) || len(res.DroppedKeys) == 0 {
		t.Errorf("已有 enum 不应被 const 覆盖: %s dropped=%v", string(res.Out), res.DroppedKeys)
	}
}

// TestUntypedStringEnumGetsStringType 无 type 的字符串枚举补 type=string。
func TestUntypedStringEnumGetsStringType(t *testing.T) {
	res, err := Normalize([]byte(`{"properties":{"x":{"enum":["a","b"]}}}`), geminiDialectForTest())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(res.Out), `"type":"STRING"`) {
		t.Errorf("无 type 字符串枚举未补 type=STRING: %s", string(res.Out))
	}
}
