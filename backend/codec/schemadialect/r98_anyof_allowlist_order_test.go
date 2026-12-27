package schemadialect

import (
	"slices"
	"testing"
)

// TestAnyOfUnwrapFiltersMergedBranchKeys 钉住：anyOf 单分支解包合并进父节点的键
// 必须重新过 PinConst 与白名单剔除，不能把方言外关键字泄进线上 schema。
func TestAnyOfUnwrapFiltersMergedBranchKeys(t *testing.T) {
	d := geminiDialectFull()
	raw := []byte(`{
		"type":"object",
		"properties":{
			"opts":{"anyOf":[{"type":"null"},{"type":"object","additionalProperties":false,"properties":{"a":{"type":"string"}},"required":["a"]}]},
			"label":{"anyOf":[{"type":"null"},{"type":"string","const":"x","minLength":2}]}
		}
	}`)
	res, err := Normalize(raw, d)
	if err != nil {
		t.Fatal(err)
	}
	props := decodeMap(t, res.Out)["properties"].(map[string]any)
	opts := props["opts"].(map[string]any)
	for _, banned := range []string{"anyOf", "additionalProperties", "minLength", "const"} {
		if _, has := opts[banned]; has {
			t.Errorf("解包后仍残留未过滤关键字 %s: %v", banned, opts)
		}
	}
	if opts["type"] != "OBJECT" || opts["nullable"] != true {
		t.Errorf("解包后 type/nullable 归一丢失: %v", opts)
	}
	label := props["label"].(map[string]any)
	enum, ok := label["enum"].([]any)
	if !ok || len(enum) != 1 || enum[0] != "x" || label["minLength"] != nil {
		t.Errorf("合并后的 const/minLength 未按 PinConst+白名单处理: %v", label)
	}
	for _, want := range []string{"additionalProperties", "minLength"} {
		if !slices.Contains(res.DroppedKeys, want) {
			t.Errorf("DroppedKeys 未记录被剔除的 %s: %v", want, res.DroppedKeys)
		}
	}
}
