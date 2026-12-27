package schemadialect

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestSanitizeOpenAIToolSchemaDropsPythonReIncompatible(t *testing.T) {
	in := `{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"name":{"type":"string","pattern":"\\p{Cc}"},
			"keep":{"type":"string","pattern":"^[a-z]+$"},
			"escaped":{"type":"string","pattern":"\\\\p{Cc}"},
			"look":{"type":"string","pattern":"(?=abc)"},
			"noncap":{"type":"string","pattern":"(?:abc)"},
			"jsNamed":{"type":"string","pattern":"(?<name>[a-z]+)"},
			"pyNamed":{"type":"string","pattern":"(?P<name>[a-z]+)"}
		},
		"patternProperties":{
			"^ok-":{"type":"string"},
			"^\\p{L}-":{"type":"integer"}
		},
		"default":{"pattern":"\\p{Lu}"},
		"const":{"pattern":"(?=x)"}
	}`
	res, err := SanitizeOpenAIToolSchema([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed || res.DroppedRegex != 4 {
		t.Fatalf("DroppedRegex = %d, Changed = %v，期望 4 处（name/look/jsNamed 三个 pattern + 1 个 patternProperties 键）", res.DroppedRegex, res.Changed)
	}
	var m map[string]any
	dec := json.NewDecoder(bytes.NewReader(res.Out))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil {
		t.Fatal(err)
	}
	props := m["properties"].(map[string]any)
	if _, ok := props["name"].(map[string]any)["pattern"]; ok {
		t.Errorf("\\p{Cc} pattern 未删: %v", props["name"])
	}
	if props["keep"].(map[string]any)["pattern"] != "^[a-z]+$" {
		t.Errorf("合法 pattern 被误删")
	}
	if props["escaped"].(map[string]any)["pattern"] != `\\p{Cc}` {
		t.Errorf("转义字面量 \\p 被误判: %v", props["escaped"])
	}
	if _, ok := props["look"].(map[string]any)["pattern"]; ok {
		t.Errorf("lookahead pattern 未删")
	}
	if props["noncap"].(map[string]any)["pattern"] != "(?:abc)" {
		t.Errorf("非捕获组 (?:...) 被误删")
	}
	if _, ok := props["jsNamed"].(map[string]any)["pattern"]; ok {
		t.Errorf("JS 命名组 (?<name> 未删")
	}
	if props["pyNamed"].(map[string]any)["pattern"] != "(?P<name>[a-z]+)" {
		t.Errorf("Python 命名组 (?P<name> 被误删")
	}
	pp := m["patternProperties"].(map[string]any)
	if _, ok := pp["^\\p{L}-"]; ok {
		t.Errorf("坏 patternProperties 键未删")
	}
	if _, ok := pp["^ok-"]; !ok {
		t.Errorf("好 patternProperties 键被误删")
	}
	// default/const 里的 pattern 是数据，原样保留。
	if m["default"].(map[string]any)["pattern"] != `\p{Lu}` {
		t.Errorf("default 数据被篡改: %v", m["default"])
	}
	if m["const"].(map[string]any)["pattern"] != "(?=x)" {
		t.Errorf("const 数据被篡改: %v", m["const"])
	}
	// 原 additionalProperties:false 因删了 1 个 patternProperties 键而补偿为该子 schema。
	ap, ok := m["additionalProperties"].(map[string]any)
	if !ok || ap["type"] != "integer" || !res.WidenedAddProps {
		t.Errorf("additionalProperties 补偿不符预期: %v (WidenedAddProps=%v)", m["additionalProperties"], res.WidenedAddProps)
	}
}

func TestSanitizeOpenAIToolSchemaTwoDroppedCompensationAnyOf(t *testing.T) {
	in := `{"type":"object","additionalProperties":false,"patternProperties":{"\\p{L}":{"type":"string"},"(?=x)":{"type":"number"}}}`
	res, err := SanitizeOpenAIToolSchema([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	if res.DroppedRegex != 2 || !res.WidenedAddProps {
		t.Fatalf("res = %+v", res)
	}
	var m map[string]any
	_ = json.Unmarshal(res.Out, &m)
	if _, ok := m["patternProperties"]; ok {
		t.Errorf("空 patternProperties 应清掉: %s", res.Out)
	}
	ap := m["additionalProperties"].(map[string]any)
	arr := ap["anyOf"].([]any)
	if len(arr) != 2 {
		t.Fatalf("anyOf 应有 2 项: %s", res.Out)
	}
}

func TestSanitizeOpenAIToolSchemaPolarityAndPrecisionAndExclusive(t *testing.T) {
	in := `{
		"type":"object",
		"not":{"pattern":"\\p{Cc}"},
		"if":{"pattern":"(?=x)"},
		"then":{"exclusiveMinimum":true},
		"properties":{
			"n":{"type":"number","minimum":9007199254740993,"exclusiveMinimum":true},
			"f":{"type":"number","minimum":5,"exclusiveMaximum":false},
			"lonely":{"type":"number","exclusiveMaximum":true}
		}
	}`
	res, err := SanitizeOpenAIToolSchema([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	s := string(res.Out)
	if !strings.Contains(s, `"not":{"pattern":"\\p{Cc}"}`) || !strings.Contains(s, `"if":{"pattern":"(?=x)"}`) {
		t.Errorf("not/if 子树被误改（极性风险）: %s", s)
	}
	if !strings.Contains(s, `"exclusiveMinimum":9007199254740993`) || strings.Contains(s, `"minimum":9007`) {
		t.Errorf("exclusiveMinimum 未精确折算大整数: %s", s)
	}
	var m map[string]any
	_ = json.Unmarshal(res.Out, &m)
	f := m["properties"].(map[string]any)["f"].(map[string]any)
	if _, ok := f["exclusiveMaximum"]; ok || f["minimum"] != float64(5) {
		t.Errorf("exclusiveMaximum:false 折叠不对: %v", f)
	}
	if res.DroppedBoolExclusive != true {
		// then 子树按设计跳过，lonely 的 exclusiveMaximum:true 应计 1 次。
		t.Errorf("DroppedBoolExclusive = %v, want true", res.DroppedBoolExclusive)
	}
}

func TestSanitizeOpenAIToolSchemaUnchangedByteStable(t *testing.T) {
	in := `{"type":"object","properties":{"a":{"type":"string","pattern":"^[a-z]+$"}}}`
	res, err := SanitizeOpenAIToolSchema([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	if res.Changed || !bytes.Equal(res.Out, []byte(in)) {
		t.Errorf("未改动时应原字节返回: %s", res.Out)
	}
}
