package gemini_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func firstDecl(t *testing.T, m map[string]any) map[string]any {
	t.Helper()
	tools := m["tools"].([]any)
	t0 := tools[0].(map[string]any)
	decls := t0["functionDeclarations"].([]any)
	return decls[0].(map[string]any)
}

func TestA1MisfitToolAndResponseRouteToJSONSchemaTrack(t *testing.T) {
	toolSchema := `{"type":"object","$defs":{"Unit":{"type":"object","properties":{"name":{"type":"string"}}}},"properties":{"unit":{"$ref":"#/$defs/Unit"},"kind":{"type":"string","const":"radar"}},"required":["unit"]}`
	rfSchema := `{"type":"object","$defs":{"Ans":{"type":"string","enum":["yes","no"]}},"properties":{"answer":{"$ref":"#/$defs/Ans"}}}`
	// Gemini 3 才允许 JSON 格式约束 + 工具并存，避免 C1 门把 response_format 丢掉。
	m, notes := encodeWithModel(t, "gemini-3-pro-preview", []ir.Tool{{Name: "lookup", Schema: toolSchema}}, &ir.ResponseFormat{Kind: ir.ResponseFormatSchema, Schema: rfSchema})

	decl := firstDecl(t, m)
	if _, has := decl["parameters"]; has {
		t.Fatalf("parameters should be omitted on misfit, got %v", decl["parameters"])
	}
	pjs, ok := decl["parametersJsonSchema"].(map[string]any)
	if !ok {
		t.Fatalf("expected parametersJsonSchema map, got %T (%v)", decl["parametersJsonSchema"], decl["parametersJsonSchema"])
	}
	if pjs["$defs"] == nil {
		t.Fatalf("$defs must survive verbatim on parametersJsonSchema: %v", pjs)
	}
	pu := pjs["properties"].(map[string]any)["unit"].(map[string]any)
	if pu["$ref"] != "#/$defs/Unit" {
		t.Fatalf("$ref must survive verbatim: %v", pu)
	}

	gc := geminiGenCfg(m)
	if _, has := gc["responseSchema"]; has {
		t.Fatalf("responseSchema should be omitted on misfit, got %v", gc["responseSchema"])
	}
	if gc["responseMimeType"] != "application/json" {
		t.Fatalf("responseMimeType must stay application/json: %v", gc)
	}
	rjs, ok := gc["responseJsonSchema"].(map[string]any)
	if !ok || rjs["$defs"] == nil {
		t.Fatalf("expected responseJsonSchema with $defs, got %v", gc["responseJsonSchema"])
	}
	for _, n := range notes {
		if strings.Contains(n, "dropped tool schema") || strings.Contains(n, "dropped response_format") || strings.Contains(n, "replaced response_format") {
			t.Fatalf("misfit routed to JSON Schema track must not report OpenAPI stripping loss: %q", n)
		}
	}
}

func TestA1MisfitToolOn25WithoutResponseFormat(t *testing.T) {
	// oneOf 不在 Gemini OpenAPI Schema 白名单内，切 parametersJsonSchema 原样保留。
	toolSchema := `{"oneOf":[{"type":"object","properties":{"a":{"type":"string"}}},{"type":"object","properties":{"b":{"type":"integer"}}}]}`
	m, notes := encodeWithModel(t, "gemini-2.5-flash", []ir.Tool{{Name: "choose", Schema: toolSchema}}, nil)
	decl := firstDecl(t, m)
	pjs, ok := decl["parametersJsonSchema"].(map[string]any)
	if !ok || pjs["oneOf"] == nil {
		t.Fatalf("root oneOf should be preserved on parametersJsonSchema for 2.5: %v", decl)
	}
	if strings.Contains(strings.Join(notes, "\n"), "tool schema") {
		t.Fatalf("unexpected tool schema loss notes: %v", notes)
	}
	// 纯对象分支的 anyOf 是 Gemini OpenAPI 原生支持的，不必切轨。
	cleanAnyOf := `{"anyOf":[{"type":"object","properties":{"a":{"type":"string"}}},{"type":"object","properties":{"b":{"type":"integer"}}}]}`
	m2, _ := encodeWithModel(t, "gemini-2.5-flash", []ir.Tool{{Name: "choose", Schema: cleanAnyOf}}, nil)
	if decl2 := firstDecl(t, m2); decl2["parameters"] == nil || decl2["parametersJsonSchema"] != nil {
		t.Fatalf("clean anyOf is natively supported by OpenAPI slot and should stay on parameters: %v", decl2)
	}
}

func TestA1CleanStrictSchemaStaysOnLegacySlots(t *testing.T) {
	toolSchema := `{"type":"object","additionalProperties":false,"properties":{"city":{"type":"string"}},"required":["city"]}`
	m, _ := encodeWithModel(t, "gemini-2.5-flash", []ir.Tool{{Name: "w", Schema: toolSchema}}, nil)
	decl := firstDecl(t, m)
	if decl["parameters"] == nil || decl["parametersJsonSchema"] != nil {
		t.Fatalf("clean OpenAPI-compatible schema must stay on parameters: %v", decl)
	}
}

func TestA1LegacyModelsNeverUseJSONSchemaSlots(t *testing.T) {
	toolSchema := `{"type":"object","$defs":{"X":{"type":"string"}},"properties":{"x":{"$ref":"#/$defs/X"}}}`
	rfSchema := toolSchema
	for _, model := range []string{"gemini-1.5-pro", "gemini-pro", "gemini-flash"} {
		// gemini-1.5-pro / gemini-pro / gemini-flash 均无工具与 JSON 同用限制或分别测试：
		// 单独测工具槽与无工具时的 responseSchema 槽。
		mt, _ := encodeWithModel(t, model, []ir.Tool{{Name: "f", Schema: toolSchema}}, nil)
		decl := firstDecl(t, mt)
		if decl["parametersJsonSchema"] != nil || decl["parameters"] == nil {
			t.Fatalf("%s: legacy model must keep parameters slot, got %v", model, decl)
		}
		mr, _ := encodeWithModel(t, model, nil, &ir.ResponseFormat{Kind: ir.ResponseFormatSchema, Schema: rfSchema})
		gc := geminiGenCfg(mr)
		if gc["responseJsonSchema"] != nil || gc["responseSchema"] == nil {
			t.Fatalf("%s: legacy model must keep responseSchema slot, got %v", model, gc)
		}
	}
}

func TestA1InboundDecodesJSONSchemaFieldsAndRoundTrips(t *testing.T) {
	in, ok := codec.Inbound(gemini.Name)
	if !ok {
		t.Fatal("gemini inbound missing")
	}
	body := []byte(`{
		"model":"gemini-2.5-flash",
		"contents":[{"role":"user","parts":[{"text":"hi"}]}],
		"tools":[{"functionDeclarations":[{
			"name":"lookup",
			"parametersJsonSchema":{"type":"object","$defs":{"U":{"type":"string"}},"properties":{"u":{"$ref":"#/$defs/U"}}}
		}]}],
		"generationConfig":{
			"responseMimeType":"application/json",
			"responseJsonSchema":{"type":"object","$defs":{"A":{"type":"string"}},"properties":{"a":{"$ref":"#/$defs/A"}}}
		}
	}`)
	req, err := in.DecodeRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(req.Tools) != 1 || !strings.Contains(req.Tools[0].Schema, `"$ref":"#/$defs/U"`) {
		t.Fatalf("inbound tool schema lost $ref: %+v", req.Tools)
	}
	if req.ResponseFormat == nil || req.ResponseFormat.Kind != ir.ResponseFormatSchema || !strings.Contains(req.ResponseFormat.Schema, `"$ref":"#/$defs/A"`) {
		t.Fatalf("inbound responseJsonSchema not decoded into schema format: %+v", req.ResponseFormat)
	}

	// 无 responseSchema 但有 responseMimeType=application/json + responseJsonSchema 优先级正确。
	// Round-trip 回 gemini-2.5-flash（无 response_format+tools 冲突场景：换用 3 系验证同轨回写）。
	req.Model = "gemini-3-flash"
	oc, _ := codec.Outbound(gemini.Name)
	raw, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	decl := firstDecl(t, out)
	if decl["parametersJsonSchema"] == nil {
		t.Fatalf("round-trip tool must return to parametersJsonSchema: %v", decl)
	}
	gc := geminiGenCfg(out)
	if gc["responseJsonSchema"] == nil || gc["responseSchema"] != nil {
		t.Fatalf("round-trip response must return to responseJsonSchema: %v", gc)
	}
}
