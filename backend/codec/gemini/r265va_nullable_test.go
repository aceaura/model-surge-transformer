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
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

const r265vaRequestBody = `{
	"model": "gemini-2.5-pro",
	"contents": [{"role": "user", "parts": [{"text": "look up nullable fields"}]}],
	"tools": [{"functionDeclarations": [{
		"name": "lookup",
		"parameters": {
			"type": "OBJECT",
			"properties": {
				"refField": {"$ref": "#/$defs/Thing", "nullable": true, "description": "ref"},
				"untypedObj": {"nullable": true, "properties": {"a": {"type": "STRING"}}},
				"nullableList": {"nullable": true, "items": {"type": "STRING"}}
			}
		}
	}]}],
	"generationConfig": {
		"responseMimeType": "application/json",
		"responseSchema": {"nullable": true, "properties": {"ok": {"type": "BOOLEAN"}}}
	}
}`

func r265vaDecodeProps(t *testing.T, raw string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("schema not JSON: %v (%s)", err, raw)
	}
	props, ok := m["properties"].(map[string]any)
	if !ok {
		t.Fatalf("schema missing properties: %s", raw)
	}
	return props
}

func r265vaHasNullType(t *testing.T, node map[string]any) bool {
	t.Helper()
	switch v := node["type"].(type) {
	case string:
		return strings.EqualFold(v, "null")
	case []any:
		for _, el := range v {
			if s, ok := el.(string); ok && strings.EqualFold(s, "null") {
				return true
			}
		}
	}
	for _, key := range []string{"anyOf", "oneOf"} {
		if arr, ok := node[key].([]any); ok {
			for _, el := range arr {
				if em, ok := el.(map[string]any); ok {
					if tv, isStr := em["type"].(string); isStr && strings.EqualFold(tv, "null") && len(em) == 1 {
						return true
					}
				}
			}
		}
	}
	return false
}

func r265vaNonNullBranch(t *testing.T, node map[string]any) map[string]any {
	t.Helper()
	if _, ok := node["nullable"]; ok {
		t.Fatalf("nullable key leaked into IR JSON Schema: %v", node)
	}
	if r265vaHasNullType(t, node) {
		if arr, ok := node["anyOf"].([]any); ok {
			for _, el := range arr {
				em, ok := el.(map[string]any)
				if ok && !r265vaHasNullType(t, em) {
					return em
				}
			}
		}
		return node
	}
	if arr, ok := node["anyOf"].([]any); ok {
		for _, el := range arr {
			em, ok := el.(map[string]any)
			if ok {
				if tv, isStr := em["type"].(string); isStr && strings.EqualFold(tv, "null") {
					continue
				}
				return em
			}
		}
	}
	return nil
}

func TestR265VAUntypedNullableSchemaKeepsNullOnToolAndResponse(t *testing.T) {
	in, ok := codec.Inbound("gemini")
	if !ok {
		t.Fatal("missing gemini inbound")
	}
	req, err := in.DecodeRequest([]byte(r265vaRequestBody))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	if len(req.Tools) != 1 || req.ResponseFormat == nil {
		t.Fatalf("unexpected decoded request: tools=%d rf=%v", len(req.Tools), req.ResponseFormat)
	}

	props := r265vaDecodeProps(t, req.Tools[0].Schema)
	refBranch := r265vaNonNullBranch(t, props["refField"].(map[string]any))
	if refBranch == nil || refBranch["$ref"] != "#/$defs/Thing" {
		t.Fatalf("refField lost $ref or null branch: %v", props["refField"])
	}
	objBranch := r265vaNonNullBranch(t, props["untypedObj"].(map[string]any))
	if objBranch == nil {
		t.Fatalf("untypedObj lost null branch: %v", props["untypedObj"])
	}
	objProps, ok := objBranch["properties"].(map[string]any)
	if !ok || objProps["a"].(map[string]any)["type"] != "string" {
		t.Fatalf("untypedObj inner type not lowercased in branch: %v", objBranch)
	}
	listBranch := r265vaNonNullBranch(t, props["nullableList"].(map[string]any))
	if listBranch == nil {
		t.Fatalf("nullableList lost null branch: %v", props["nullableList"])
	}
	items, ok := listBranch["items"].(map[string]any)
	if !ok || items["type"] != "string" {
		t.Fatalf("nullableList items type not lowercased: %v", listBranch)
	}

	var rfSchema map[string]any
	if err := json.Unmarshal([]byte(req.ResponseFormat.Schema), &rfSchema); err != nil {
		t.Fatalf("responseFormat schema JSON: %v", err)
	}
	rfBranch := r265vaNonNullBranch(t, rfSchema)
	if rfBranch == nil {
		t.Fatalf("responseSchema root lost null branch: %s", req.ResponseFormat.Schema)
	}
	rfProps, ok := rfBranch["properties"].(map[string]any)
	if !ok || rfProps["ok"].(map[string]any)["type"] != "boolean" {
		t.Fatalf("responseSchema branch properties not lowercased: %v", rfBranch)
	}
}

func TestR265VAUntypedNullableCrossFamilyOutboundSchemas(t *testing.T) {
	in, ok := codec.Inbound("gemini")
	if !ok {
		t.Fatal("missing gemini inbound")
	}
	req, err := in.DecodeRequest([]byte(r265vaRequestBody))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}

	// Anthropic outbound input_schema.
	anthOC, ok := codec.Outbound("anthropic")
	if !ok {
		t.Fatal("missing anthropic outbound")
	}
	anthBody, err := anthOC.EncodeRequest(req.Clone())
	if err != nil {
		t.Fatalf("anthropic EncodeRequest: %v", err)
	}
	var anthWire map[string]any
	if err := json.Unmarshal(anthBody, &anthWire); err != nil {
		t.Fatal(err)
	}
	anthTools := anthWire["tools"].([]any)
	anthSchema := anthTools[0].(map[string]any)["input_schema"].(map[string]any)
	anthProps := anthSchema["properties"].(map[string]any)
	for _, key := range []string{"refField", "untypedObj", "nullableList"} {
		if !r265vaHasNullType(t, anthProps[key].(map[string]any)) {
			t.Fatalf("anthropic %s lost null branch: %v", key, anthProps[key])
		}
	}

	// chat_completions outbound function parameters (may use parameters track).
	chatOC, ok := codec.Outbound("chat_completions")
	if !ok {
		t.Fatal("missing chat_completions outbound")
	}
	chatBody, err := chatOC.EncodeRequest(req.Clone())
	if err != nil {
		t.Fatalf("chat_completions EncodeRequest: %v", err)
	}
	var chatWire map[string]any
	if err := json.Unmarshal(chatBody, &chatWire); err != nil {
		t.Fatal(err)
	}
	chatTools := chatWire["tools"].([]any)
	chatFn := chatTools[0].(map[string]any)["function"].(map[string]any)
	chatProps := chatFn["parameters"].(map[string]any)["properties"].(map[string]any)
	for _, key := range []string{"refField", "untypedObj", "nullableList"} {
		if !r265vaHasNullType(t, chatProps[key].(map[string]any)) {
			t.Fatalf("chat_completions %s lost null branch: %v", key, chatProps[key])
		}
	}
}

func TestR265VAPositiveControlTypedNullableRoundTrip(t *testing.T) {
	body := `{
		"model": "gemini-2.5-pro",
		"contents": [{"role": "user", "parts": [{"text": "hi"}]}],
		"tools": [{"functionDeclarations": [{
			"name": "typed",
			"parameters": {"type": "OBJECT", "properties": {
				"s": {"type": "STRING", "nullable": true},
				"choice": {"nullable": true, "anyOf": [{"type": "STRING"}, {"type": "INTEGER"}]}
			}}
		}]}]
	}`
	in, ok := codec.Inbound("gemini")
	if !ok {
		t.Fatal("missing gemini inbound")
	}
	var irReq *ir.Request
	irReq, err := in.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	props := r265vaDecodeProps(t, irReq.Tools[0].Schema)
	sMap := props["s"].(map[string]any)
	if !r265vaHasNullType(t, sMap) {
		t.Fatalf("control s lost null type: %v", sMap)
	}
	cMap := props["choice"].(map[string]any)
	cArr, ok := cMap["anyOf"].([]any)
	if !ok || len(cArr) != 3 || !r265vaHasNullType(t, cMap) {
		t.Fatalf("control choice anyOf = %v", cMap)
	}

	oc, ok := codec.Outbound("gemini")
	if !ok {
		t.Fatal("missing gemini outbound")
	}
	outBody, err := oc.EncodeRequest(irReq)
	if err != nil {
		t.Fatalf("gemini EncodeRequest: %v", err)
	}
	if !strings.Contains(string(outBody), "nullable") && !strings.Contains(string(outBody), `"null"`) {
		t.Fatalf("gemini outbound lost nullability entirely: %s", outBody)
	}
}
