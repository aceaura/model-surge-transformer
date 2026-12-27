package codec_test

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

func r260waDecode(t *testing.T, proto, body string) *ir.Request {
	t.Helper()
	ic, ok := codec.Inbound(proto)
	if !ok {
		t.Fatalf("inbound %q missing", proto)
	}
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("%s DecodeRequest: %v", proto, err)
	}
	return req
}

func r260waEncodeBody(t *testing.T, proto string, req *ir.Request) []byte {
	t.Helper()
	oc, ok := codec.Outbound(proto)
	if !ok {
		t.Fatalf("outbound %q missing", proto)
	}
	body, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("%s EncodeRequest: %v", proto, err)
	}
	return body
}

func r260waEncodeMap(t *testing.T, proto string, req *ir.Request) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(r260waEncodeBody(t, proto, req), &m); err != nil {
		t.Fatalf("unmarshal %s encoded body: %v", proto, err)
	}
	return m
}

func r260waGeminiDecls(t *testing.T, m map[string]any) []any {
	t.Helper()
	tools, ok := m["tools"].([]any)
	if !ok || len(tools) == 0 {
		t.Fatalf("gemini encoded body missing tools array: %+v", m)
	}
	decls, ok := tools[0].(map[string]any)["functionDeclarations"].([]any)
	if !ok {
		t.Fatalf("gemini encoded tools missing functionDeclarations: %+v", tools[0])
	}
	return decls
}

func TestR260WAGeminiToolResponseSchemaRoundTrip(t *testing.T) {
	body := `{
		"contents":[{"role":"user","parts":[{"text":"weather then quote"}]}],
		"tools":[{"functionDeclarations":[
			{"name":"get_weather","description":"weather tool",
			 "parameters":{"type":"OBJECT","properties":{"city":{"type":"STRING"}}},
			 "response":{"type":"OBJECT","properties":{"temp_c":{"type":"NUMBER"}},"required":["temp_c"]}},
			{"name":"get_quote","description":"quote tool",
			 "parameters":{"type":"object","properties":{"symbol":{"type":"string"}}},
			 "responseJsonSchema":{"type":"object","properties":{"price":{"type":"number"}},"required":["price"]}}
		]}]
	}`
	req := r260waDecode(t, "gemini", body)
	decls := r260waGeminiDecls(t, r260waEncodeMap(t, "gemini", req.Clone()))
	if len(decls) != 2 {
		t.Fatalf("expected 2 declarations, got %d", len(decls))
	}
	d0 := decls[0].(map[string]any)
	resp0, ok := d0["response"].(map[string]any)
	if !ok {
		t.Fatalf("same-family roundtrip dropped FunctionDeclaration.response: %+v", d0)
	}
	props0, _ := resp0["properties"].(map[string]any)
	temp0, _ := props0["temp_c"].(map[string]any)
	if temp0["type"] != "NUMBER" || resp0["type"] != "OBJECT" {
		t.Errorf("response OpenAPI schema track mutated: %+v", resp0)
	}
	if _, dup := d0["responseJsonSchema"]; dup {
		t.Errorf("response and responseJsonSchema are mutually exclusive but both written: %+v", d0)
	}
	d1 := decls[1].(map[string]any)
	rjs1, ok := d1["responseJsonSchema"].(map[string]any)
	if !ok {
		t.Fatalf("same-family roundtrip dropped FunctionDeclaration.responseJsonSchema: %+v", d1)
	}
	if rjs1["type"] != "object" {
		t.Errorf("responseJsonSchema type changed: %+v", rjs1)
	}
	if _, dup := d1["response"]; dup {
		t.Errorf("responseJsonSchema declaration also emitted response: %+v", d1)
	}
	oc, _ := codec.Outbound("gemini")
	if lo, ok := oc.(codec.LossyEncoder); ok {
		_, notes, err := lo.EncodeRequestLossy(req)
		if err != nil {
			t.Fatalf("gemini EncodeRequestLossy: %v", err)
		}
		for _, n := range notes {
			if strings.Contains(n, "response schema") {
				t.Errorf("gemini same-family roundtrip reported response schema loss: %s", n)
			}
		}
	}
}

func TestR260WAGeminiToolResponseSchemaSnakeCaseAndCrossFamily(t *testing.T) {
	body := `{
		"contents":[{"role":"user","parts":[{"text":"time please"}]}],
		"tools":[{"function_declarations":[
			{"name":"get_time","parameters":{"type":"object"},
			 "response_json_schema":{"type":"object","properties":{"wxSecretFieldMarker":{"type":"string"}},"required":["wxSecretFieldMarker"]}}
		]}]
	}`
	req := r260waDecode(t, "gemini", body)
	decls := r260waGeminiDecls(t, r260waEncodeMap(t, "gemini", req.Clone()))
	d0 := decls[0].(map[string]any)
	if _, ok := d0["responseJsonSchema"]; !ok {
		t.Fatalf("snake_case response_json_schema (google-genai wire key) was not preserved as canonical responseJsonSchema: %+v", d0)
	}
	if _, bad := d0["response_json_schema"]; bad {
		t.Errorf("non-canonical response_json_schema key leaked into protojson output: %+v", d0)
	}
	for _, target := range []string{"chat_completions", "responses", "anthropic"} {
		oc, _ := codec.Outbound(target)
		notes := strings.Join(codec.DescribeLossy(req, target, oc.Caps()), "; ")
		if !strings.Contains(notes, "response schema") || !strings.Contains(notes, "dropped") {
			t.Errorf("%s: expected dropped response schema note, got: %s", target, notes)
		}
		if strings.Contains(notes, "wxSecretFieldMarker") {
			t.Errorf("%s: loss note echoed schema property name: %s", target, notes)
		}
		out := string(r260waEncodeBody(t, target, req))
		if strings.Contains(out, "wxSecretFieldMarker") {
			t.Errorf("%s: cross-family tool unexpectedly leaked unmodeled response schema body: %s", target, out)
		}
	}
}

func TestR260WAPositiveGeminiToolWithoutResponseSchemaUnchanged(t *testing.T) {
	body := `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[{"functionDeclarations":[{"name":"ping","parameters":{"type":"object"}}]}]}`
	req := r260waDecode(t, "gemini", body)
	decls := r260waGeminiDecls(t, r260waEncodeMap(t, "gemini", req))
	d0 := decls[0].(map[string]any)
	for _, k := range []string{"response", "responseJsonSchema", "response_json_schema"} {
		if _, ok := d0[k]; ok {
			t.Errorf("key %q invented when client did not supply it: %+v", k, d0)
		}
	}
	for _, name := range []string{"anthropic", "chat_completions", "responses", "gemini"} {
		oc, _ := codec.Outbound(name)
		for _, n := range codec.DescribeLossy(req, name, oc.Caps()) {
			if strings.Contains(n, "response schema") {
				t.Errorf("%s: unexpected response schema loss note when absent: %s", name, n)
			}
		}
	}
}
