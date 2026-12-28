// Placement: backend/codec/r299wc_additionalprops_track_test.go (package codec_test)
// Run: go test ./codec -run TestR299WC -count=1 -v
package codec_test

import (
	"encoding/json"
	"testing"

	transformer "github.com/aceaura/model-surge-transformer/backend"
	"github.com/aceaura/model-surge-transformer/backend/codec"
)

func r299wcEncodeGemini(t *testing.T, chatBody string, model string) map[string]any {
	t.Helper()
	tr, err := transformer.New()
	if err != nil {
		t.Fatal(err)
	}
	dres, err := tr.DecodeRequest(codec.ProtocolChatCompletions, []byte(chatBody))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	res, err := tr.EncodeRequestFrom(codec.ProtocolChatCompletions, dres.Request, transformer.Target{Protocol: codec.ProtocolGemini, NativeModel: model})
	if err != nil {
		t.Fatalf("EncodeRequestFrom: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(res.Body, &out); err != nil {
		t.Fatalf("unmarshal gemini request: %v", err)
	}
	return out
}

func r299wcFirstFuncDecl(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	tools, ok := body["tools"].([]any)
	if !ok || len(tools) == 0 {
		t.Fatalf("no tools array in gemini body: %v", body)
	}
	decls := tools[0].(map[string]any)["functionDeclarations"].([]any)
	if len(decls) == 0 {
		t.Fatal("no functionDeclarations")
	}
	return decls[0].(map[string]any)
}

func r299wcAssertLabelsAdditionalPropsType(t *testing.T, schema any, wantType string) {
	t.Helper()
	m, ok := schema.(map[string]any)
	if !ok {
		t.Fatalf("schema not an object: %T", schema)
	}
	props, _ := m["properties"].(map[string]any)
	labels, _ := props["labels"].(map[string]any)
	if labels == nil {
		t.Fatalf("labels property missing in %v", m)
	}
	ap, ok := labels["additionalProperties"].(map[string]any)
	if !ok {
		t.Fatalf("labels.additionalProperties schema dropped (labels=%v)", labels)
	}
	if ap["type"] != wantType {
		t.Fatalf("labels.additionalProperties.type = %v, want %s", ap["type"], wantType)
	}
}

const r299wcToolChatReq = `{"model":"gpt-4o","messages":[{"role":"user","content":"tag it"}],"tools":[{"type":"function","function":{"name":"set_labels","description":"Set labels on object","parameters":{"type":"object","additionalProperties":false,"required":["labels"],"properties":{"labels":{"type":"object","additionalProperties":{"type":"string"}}}}}}]}`

const r299wcRFChatReq = `{"model":"gpt-4o","messages":[{"role":"user","content":"extract"}],"response_format":{"type":"json_schema","json_schema":{"name":"extract_labels","strict":true,"schema":{"type":"object","additionalProperties":false,"required":["labels"],"properties":{"labels":{"type":"object","additionalProperties":{"type":"integer"}}}}}}}`

func TestR299WCSchemaValuedAdditionalPropsToolTrack(t *testing.T) {
	body := r299wcEncodeGemini(t, r299wcToolChatReq, "gemini-2.5-pro")
	decl := r299wcFirstFuncDecl(t, body)
	if decl["parametersJsonSchema"] == nil {
		t.Fatalf("expected parametersJsonSchema track for schema-valued additionalProperties, got parameters=%v", decl["parameters"])
	}
	if decl["parameters"] != nil {
		t.Fatalf("parameters and parametersJsonSchema are mutually exclusive, both present: %v", decl)
	}
	r299wcAssertLabelsAdditionalPropsType(t, decl["parametersJsonSchema"], "string")
}

func TestR299WCSchemaValuedAdditionalPropsResponseFormatTrack(t *testing.T) {
	body := r299wcEncodeGemini(t, r299wcRFChatReq, "gemini-2.5-pro")
	cfg, ok := body["generationConfig"].(map[string]any)
	if !ok {
		t.Fatalf("missing generationConfig: %v", body)
	}
	if cfg["responseJsonSchema"] == nil {
		t.Fatalf("expected responseJsonSchema track, got responseSchema=%v", cfg["responseSchema"])
	}
	if cfg["responseSchema"] != nil {
		t.Fatalf("responseSchema must be omitted when responseJsonSchema is set: %v", cfg)
	}
	if cfg["responseMimeType"] != "application/json" {
		t.Fatalf("responseMimeType required with responseJsonSchema, got %v", cfg["responseMimeType"])
	}
	r299wcAssertLabelsAdditionalPropsType(t, cfg["responseJsonSchema"], "integer")
}

// Control 1: boolean additionalProperties false/true remain exempt (no misfit switch).
func TestR299WCBoolAdditionalPropsExemptControl(t *testing.T) {
	cleanFalse := `{"type":"object","additionalProperties":false,"properties":{"a":{"type":"string"}},"required":["a"]}`
	if codec.GeminiToolParametersMisfit("gemini-2.5-pro", cleanFalse) {
		t.Fatal("additionalProperties:false must stay exempt")
	}
	cleanTrue := `{"type":"object","additionalProperties":true,"properties":{"a":{"type":"string"}}}`
	if codec.GeminiToolParametersMisfit("gemini-2.5-pro", cleanTrue) {
		t.Fatal("additionalProperties:true must stay exempt")
	}
	body := r299wcEncodeGemini(t, `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function","function":{"name":"f","parameters":`+cleanFalse+`}}]}`, "gemini-2.5-pro")
	decl := r299wcFirstFuncDecl(t, body)
	if decl["parameters"] == nil || decl["parametersJsonSchema"] != nil {
		t.Fatalf("clean strict bool additionalProperties tool should stay on parameters: %v", decl)
	}
}

// Control 2: legacy models without JSON Schema track never switch.
func TestR299WCLegacyModelNoSwitchControl(t *testing.T) {
	if codec.GeminiToolParametersMisfit("gemini-1.5-pro", `{"type":"object","additionalProperties":{"type":"string"}}`) {
		t.Fatal("legacy gemini-1.5-pro must not switch to parametersJsonSchema")
	}
	body := r299wcEncodeGemini(t, r299wcToolChatReq, "gemini-1.5-pro")
	decl := r299wcFirstFuncDecl(t, body)
	if decl["parametersJsonSchema"] != nil {
		t.Fatalf("legacy model must not emit parametersJsonSchema: %v", decl)
	}
}
