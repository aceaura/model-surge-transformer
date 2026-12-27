package gemini

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
)

func TestR53LowercaseSchemaTypesSchemaPositionsOnly(t *testing.T) {
	in := `{
		"type": "OBJECT",
		"propertyOrdering": ["z", "a"],
		"properties": {
			"x": {"type": "STRING", "nullable": true, "example": "abc"},
			"z": {"type": "OBJECT", "nullable": true, "propertyOrdering": ["k"],
				"const": {"type": "OBJECT", "inner": {"type": "BOOLEAN"}},
				"default": {"type": "STRING"},
				"properties": {"k": {"type": "STRING"}}},
			"arr": {"type": "ARRAY", "items": {"type": "INTEGER"}, "minimum": "1", "maximum": "1e3"},
			"choice": {"nullable": true, "anyOf": [{"type": "STRING"}, {"type": "INTEGER"}]},
			"map": {"type": "OBJECT", "additionalProperties": {"type": "STRING"}, "propertyOrdering": ["a"]}
		},
		"anyOf": [{"type": "OBJECT", "required": ["x"]}, {"type": "NULL"}]
	}`
	got := lowercaseSchemaTypes(json.RawMessage(in))
	var m map[string]any
	if err := json.Unmarshal([]byte(got), &m); err != nil {
		t.Fatalf("输出不是合法 JSON: %v", err)
	}
	if _, ok := m["propertyOrdering"]; ok {
		t.Fatalf("顶层 propertyOrdering 未剔除: %s", got)
	}
	if m["type"] != "object" {
		t.Fatalf("顶层 type = %v", m["type"])
	}
	anyOf := m["anyOf"].([]any)
	for i, b := range anyOf {
		bm := b.(map[string]any)
		if i == 0 && bm["type"] != "object" {
			t.Fatalf("anyOf[0].type = %v", bm["type"])
		}
		if i == 1 && bm["type"] != "null" {
			t.Fatalf("anyOf[1].type = %v", bm["type"])
		}
	}

	props := m["properties"].(map[string]any)
	x := props["x"].(map[string]any)
	if !reflect.DeepEqual(x["type"], []any{"string", "null"}) {
		t.Errorf("x.type = %v，期望 [string null]", x["type"])
	}
	if _, ok := x["nullable"]; ok {
		t.Errorf("x.nullable 未删除")
	}
	if !reflect.DeepEqual(x["examples"], []any{"abc"}) {
		t.Errorf("x.examples = %v", x["examples"])
	}
	if _, ok := x["example"]; ok {
		t.Errorf("x.example 未删除")
	}

	z := props["z"].(map[string]any)
	if !reflect.DeepEqual(z["type"], []any{"object", "null"}) {
		t.Errorf("z.type = %v", z["type"])
	}
	if _, ok := z["propertyOrdering"]; ok {
		t.Errorf("子级 propertyOrdering 未剔除")
	}
	wantConst := map[string]any{"type": "OBJECT", "inner": map[string]any{"type": "BOOLEAN"}}
	if !reflect.DeepEqual(z["const"], wantConst) {
		t.Errorf("const 用户数据被篡改: %v", z["const"])
	}
	if !reflect.DeepEqual(z["default"], map[string]any{"type": "STRING"}) {
		t.Errorf("default 用户数据被篡改: %v", z["default"])
	}
	zp := z["properties"].(map[string]any)
	if zp["k"].(map[string]any)["type"] != "string" {
		t.Errorf("z.properties.k 未下钻清洗: %v", zp["k"])
	}

	arr := props["arr"].(map[string]any)
	if arr["items"].(map[string]any)["type"] != "integer" {
		t.Errorf("items.type 未小写: %v", arr["items"])
	}
	// json.Unmarshal 到 any 后 json.Number 会变成 float64 语义检查，这里检查类型为数字。
	if _, ok := arr["minimum"].(float64); !ok {
		t.Errorf("minimum 字符串边界未还原为数字: %T %v", arr["minimum"], arr["minimum"])
	}
	if _, ok := arr["maximum"].(float64); !ok {
		t.Errorf("maximum 字符串边界未还原为数字: %T %v", arr["maximum"], arr["maximum"])
	}

	ch := props["choice"].(map[string]any)
	if _, ok := ch["nullable"]; ok {
		t.Errorf("choice.nullable 未删除")
	}
	chAny := ch["anyOf"].([]any)
	if len(chAny) != 3 || chAny[2].(map[string]any)["type"] != "null" {
		t.Errorf("choice.anyOf 未追加 null 分支: %v", chAny)
	}

	mp := props["map"].(map[string]any)
	if mp["additionalProperties"].(map[string]any)["type"] != "string" {
		t.Errorf("additionalProperties 未小写: %v", mp["additionalProperties"])
	}
}

func TestR53DecodeRequestToolAndResponseSchemaNullableRoundTrip(t *testing.T) {
	body := []byte(`{
		"model": "gemini-2.5-pro",
		"contents": [{"role": "user", "parts": [{"text": "hi"}]}],
		"tools": [{"functionDeclarations": [{
			"name": "f",
			"parameters": {"type": "OBJECT", "properties": {
				"p": {"type": "STRING", "nullable": true},
				"meta": {"type": "OBJECT", "const": {"type": "STRING"}}
			}}
		}]}],
		"generationConfig": {
			"responseMimeType": "application/json",
			"responseSchema": {"type": "OBJECT", "nullable": true, "properties": {"a": {"type": "STRING", "nullable": true}}}
		}
	}`)
	irReq, err := DecodeRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(irReq.Tools) != 1 || irReq.ResponseFormat == nil {
		t.Fatalf("DecodeRequest 结果不完整: tools=%d rf=%v", len(irReq.Tools), irReq.ResponseFormat)
	}
	var ts map[string]any
	if err := json.Unmarshal([]byte(irReq.Tools[0].Schema), &ts); err != nil {
		t.Fatal(err)
	}
	tp := ts["properties"].(map[string]any)
	if !reflect.DeepEqual(tp["p"].(map[string]any)["type"], []any{"string", "null"}) {
		t.Fatalf("工具 p.type = %v", tp["p"])
	}
	if !reflect.DeepEqual(tp["meta"].(map[string]any)["const"], map[string]any{"type": "STRING"}) {
		t.Fatalf("const 被改: %v", tp["meta"])
	}

	// 出站回 Gemini 时 CollapseUnionType 应还原 nullable:true 且 type 大写。
	oc, ok := codec.Outbound("gemini")
	if !ok {
		t.Fatal("missing gemini outbound")
	}
	outBody, err := oc.EncodeRequest(irReq)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]any
	_ = json.Unmarshal(outBody, &wire)
	tools := wire["tools"].([]any)
	decl := tools[0].(map[string]any)["functionDeclarations"].([]any)[0].(map[string]any)
	// type 含 null 联合属 OpenAPI misfit：出站 Gemini 走 parametersJsonSchema 原生
	// JSON Schema 轨道原样携带 ["string","null"]；若落 OpenAPI parameters 轨道则折成
	// STRING + nullable:true。两轨都合法且无损。
	if pj, ok := decl["parametersJsonSchema"].(map[string]any); ok {
		pOut := pj["properties"].(map[string]any)["p"].(map[string]any)
		if !reflect.DeepEqual(pOut["type"], []any{"string", "null"}) {
			t.Fatalf("parametersJsonSchema 轨道 p.type = %v", pOut["type"])
		}
	} else {
		params := decl["parameters"].(map[string]any)
		pOut := params["properties"].(map[string]any)["p"].(map[string]any)
		if pOut["type"] != "STRING" || pOut["nullable"] != true {
			t.Fatalf("parameters 轨道 nullable 未还原: %v", pOut)
		}
	}
}
