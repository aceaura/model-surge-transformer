package schemadialect

import (
	"encoding/json"
	"strings"
	"testing"
)

func geminiDialectFull() Dialect {
	return Dialect{
		Allow: []string{
			"anyOf", "default", "description", "enum", "example", "format",
			"items", "maxProperties", "maximum", "minProperties", "minimum",
			"nullable", "pattern", "properties", "propertyOrdering",
			"required", "type",
		},
		StringEnumOnly:         true,
		PinConst:               true,
		NormalizeAnyOfNullable: true,
		EnsureArrayItems:       true,
		UppercaseType:          true,
		CollapseUnionType:      true,
		OmitEmptyProperties:    true,
	}
}

func decodeMap(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal %s: %v", string(raw), err)
	}
	return m
}

// TestAnyOfNullFoldsToNullable 覆盖 R7-A4：anyOf null 分支不得变成 "NULL"。
func TestAnyOfNullFoldsToNullable(t *testing.T) {
	d := geminiDialectFull()

	// 1. 经典可选字段：单非 null + null -> 解包 + nullable:true + 类型大写
	res, err := Normalize([]byte(`{"type":"object","properties":{"opt":{"description":"opt field","anyOf":[{"type":"string"},{"type":"null"}],"default":"x"}}}`), d)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(res.Out), `"NULL"`) {
		t.Fatalf("非法 NULL 类型泄漏: %s", string(res.Out))
	}
	opt := decodeMap(t, res.Out)["properties"].(map[string]any)["opt"].(map[string]any)
	if opt["type"] != "STRING" || opt["nullable"] != true || opt["description"] != "opt field" || opt["default"] != "x" {
		t.Errorf("解包结果错: %v", opt)
	}
	if _, has := opt["anyOf"]; has {
		t.Errorf("单分支仍残留 anyOf: %v", opt)
	}

	// 2. 多非 null + null + 兄弟键 -> 保留多分支 anyOf，分支 nullable=true，兄弟键剥离，description 下沉
	res2, err := Normalize([]byte(`{"anyOf":[{"type":"string"},{"type":"integer"},{"type":"null"}],"default":"a","description":"pick"}`), d)
	if err != nil {
		t.Fatal(err)
	}
	m2 := decodeMap(t, res2.Out)
	if len(m2) != 1 {
		t.Errorf("anyOf 兄弟键未剥离干净: %v", m2)
	}
	branches := m2["anyOf"].([]any)
	if len(branches) != 2 {
		t.Fatalf("branches=%v, want 2", branches)
	}
	for _, br := range branches {
		bm := br.(map[string]any)
		if bm["nullable"] != true || bm["description"] != "pick" || bm["type"] == "NULL" {
			t.Errorf("分支未标 nullable/description: %v", bm)
		}
	}

	// 3. 全 null anyOf -> 退成 STRING + nullable:true，不出现 NULL
	res3, err := Normalize([]byte(`{"anyOf":[{"type":"null"},{"type":"null"}]}`), d)
	if err != nil {
		t.Fatal(err)
	}
	m3 := decodeMap(t, res3.Out)
	if strings.Contains(string(res3.Out), `"NULL"`) || m3["type"] != "STRING" || m3["nullable"] != true {
		t.Errorf("全 null anyOf 处理错: %v", m3)
	}
}

// TestArrayItemsDefaultFilled 数组缺 items 或空 items 补 OBJECT items。
func TestArrayItemsDefaultFilled(t *testing.T) {
	res, err := Normalize([]byte(`{"type":"array","items":{}}`), geminiDialectFull())
	if err != nil {
		t.Fatal(err)
	}
	m := decodeMap(t, res.Out)
	items := m["items"].(map[string]any)
	if items["type"] != "OBJECT" {
		t.Errorf("空 items 未补 OBJECT: %v", items)
	}

	res2, err := Normalize([]byte(`{"type":"object","properties":{"list":{"type":"array"},"opt":{"anyOf":[{"type":"array"},{"type":"null"}]}}}`), geminiDialectFull())
	if err != nil {
		t.Fatal(err)
	}
	props := decodeMap(t, res2.Out)["properties"].(map[string]any)
	for _, k := range []string{"list", "opt"} {
		pm := props[k].(map[string]any)
		if pm["type"] != "ARRAY" {
			t.Errorf("%s type=%v want ARRAY", k, pm["type"])
		}
		it, ok := pm["items"].(map[string]any)
		if !ok || it["type"] != "OBJECT" {
			t.Errorf("%s items 未补 OBJECT: %v", k, pm["items"])
		}
	}
}
