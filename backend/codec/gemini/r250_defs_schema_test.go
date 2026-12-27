// Placement: backend/codec/gemini/r245t_defs_schema_test.go (package gemini_test)
package gemini_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
)

func r245tbToolSchema(t *testing.T, proto string) map[string]any {
	t.Helper()
	gin, ok := codec.Inbound("gemini")
	if !ok {
		t.Fatal("gemini inbound missing")
	}
	body := `{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"lookup"}]}],"tools":[{"functionDeclarations":[{"name":"lookup","parameters":{` +
		`"type":"OBJECT","properties":{"q":{"type":"STRING"}},"required":["q"],` +
		`"$defs":{"Filter":{"type":"OBJECT","propertyOrdering":["tag"],"properties":{"tag":{"type":"STRING","example":"blue"}}},"NullableS":{"type":"STRING","nullable":true}},` +
		`"defs":{"Inner":{"type":"NUMBER"},"Nested":{"type":"ARRAY","items":{"type":"OBJECT","properties":{"k":{"type":"BOOLEAN"}}}}},` +
		`"definitions":{"Legacy":{"type":"INTEGER"}}` +
		`}}]}]}`
	req, err := gin.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	out, ok := codec.Outbound(proto)
	if !ok {
		t.Fatalf("outbound %s missing", proto)
	}
	enc, err := out.EncodeRequest(req)
	if err != nil {
		t.Fatalf("EncodeRequest(%s): %v", proto, err)
	}
	var m map[string]any
	if err := json.Unmarshal(enc, &m); err != nil {
		t.Fatalf("unmarshal encoded request: %v", err)
	}
	tools := m["tools"].([]any)
	t0 := tools[0].(map[string]any)
	var params map[string]any
	if proto == "anthropic" {
		params = t0["input_schema"].(map[string]any)
	} else if proto == "chat_completions" {
		params = t0["function"].(map[string]any)["parameters"].(map[string]any)
	} else {
		params = t0["parameters"].(map[string]any)
	}
	return params
}

func TestR245TBDefinitionMapsLoweredAcrossTargets(t *testing.T) {
	for _, proto := range []string{"chat_completions", "anthropic", "responses"} {
		t.Run(proto, func(t *testing.T) {
			params := r245tbToolSchema(t, proto)
			if params["type"] != "object" {
				t.Errorf("root type = %v, want object", params["type"])
			}
			dollarDefs := params["$defs"].(map[string]any)
			filter := dollarDefs["Filter"].(map[string]any)
			if filter["type"] != "object" {
				t.Errorf("$defs.Filter.type = %v, want object", filter["type"])
			}
			if _, ok := filter["propertyOrdering"]; ok {
				t.Errorf("$defs.Filter still carries Gemini-only propertyOrdering: %v", filter)
			}
			tag := filter["properties"].(map[string]any)["tag"].(map[string]any)
			if tag["type"] != "string" {
				t.Errorf("$defs.Filter.properties.tag.type = %v, want string", tag["type"])
			}
			if _, ok := tag["example"]; ok {
				t.Errorf("tag still has un-folded example key: %v", tag)
			}
			ns := dollarDefs["NullableS"].(map[string]any)
			b, _ := json.Marshal(ns["type"])
			if strings.Contains(string(b), "STRING") || !strings.Contains(string(b), "string") || !strings.Contains(string(b), "null") {
				t.Errorf("$defs.NullableS.type = %s, want lowercase string+null union", b)
			}
			if _, ok := ns["nullable"]; ok {
				t.Errorf("$defs.NullableS still has nullable key: %v", ns)
			}
			defs := params["defs"].(map[string]any)
			if defs["Inner"].(map[string]any)["type"] != "number" {
				t.Errorf("defs.Inner.type = %v, want number", defs["Inner"].(map[string]any)["type"])
			}
			nested := defs["Nested"].(map[string]any)
			if nested["type"] != "array" {
				t.Errorf("defs.Nested.type = %v, want array", nested["type"])
			}
			nitem := nested["items"].(map[string]any)
			if nitem["type"] != "object" || nitem["properties"].(map[string]any)["k"].(map[string]any)["type"] != "boolean" {
				t.Errorf("defs.Nested.items not lowered: %v", nitem)
			}
			definitions := params["definitions"].(map[string]any)
			if definitions["Legacy"].(map[string]any)["type"] != "integer" {
				t.Errorf("definitions.Legacy.type = %v, want integer", definitions["Legacy"].(map[string]any)["type"])
			}
		})
	}
}

func TestR245TBResponseSchemaDefinitionMapsLowered(t *testing.T) {
	gin, _ := codec.Inbound("gemini")
	body := `{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"give json"}]}],` +
		`"generationConfig":{"responseSchema":{"type":"OBJECT","properties":{"out":{"$ref":"#/$defs/Out"}},"$defs":{"Out":{"type":"OBJECT","properties":{"n":{"type":"INT64"}}}}}}}`
	req, err := gin.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	if req.ResponseFormat == nil {
		t.Fatal("ResponseFormat nil")
	}
	var rs map[string]any
	if err := json.Unmarshal([]byte(req.ResponseFormat.Schema), &rs); err != nil {
		t.Fatal(err)
	}
	out := rs["$defs"].(map[string]any)["Out"].(map[string]any)
	if out["type"] != "object" || out["properties"].(map[string]any)["n"].(map[string]any)["type"] != "int64" {
		t.Errorf("responseSchema $defs.Out not lowered: %v", out)
	}
}

func TestR245TBPositivePropertiesItemsAndDataValuesUnchanged(t *testing.T) {
	gin, _ := codec.Inbound("gemini")
	body := `{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"x"}]}],"tools":[{"functionDeclarations":[{"name":"f","parameters":{"type":"OBJECT","properties":{"mode":{"type":"STRING","enum":["OBJECT","STOP"]},"cfg":{"type":"OBJECT","default":{"type":"OBJECT"}},"list":{"type":"ARRAY","items":{"type":"STRING"}}}}}]}]}`
	req, err := gin.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	ch, _ := codec.Outbound("chat_completions")
	enc, err := ch.EncodeRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	json.Unmarshal(enc, &m)
	params := m["tools"].([]any)[0].(map[string]any)["function"].(map[string]any)["parameters"].(map[string]any)
	props := params["properties"].(map[string]any)
	if props["list"].(map[string]any)["items"].(map[string]any)["type"] != "string" {
		t.Errorf("items type not lowered: %v", props)
	}
	enumVals := props["mode"].(map[string]any)["enum"].([]any)
	if enumVals[0] != "OBJECT" || enumVals[1] != "STOP" {
		t.Errorf("enum data values must stay verbatim: %v", enumVals)
	}
	defObj := props["cfg"].(map[string]any)["default"].(map[string]any)
	if defObj["type"] != "OBJECT" {
		t.Errorf("default data object must not be lowercased: %v", defObj)
	}
}
