package anthropic_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/codec/schemadialect"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r237zpaBool(b bool) *bool { return &b }

func r237zpaEncodeTool(t *testing.T, name, schema string) (map[string]any, []string) {
	t.Helper()
	oc, ok := codec.Outbound("anthropic")
	if !ok {
		t.Fatal("anthropic outbound missing")
	}
	le, ok := oc.(codec.LossyEncoder)
	if !ok {
		t.Fatal("anthropic not lossy encoder")
	}
	req := &ir.Request{
		Model:     "claude-sonnet-4-6",
		MaxTokens: 256,
		Messages: []ir.Message{
			{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "look up weather"}}},
			{Role: ir.RoleAssistant, Content: []ir.Block{{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "toolu_01WxYzAbCd", Name: name, Input: `{"q":"https://example.com"}`}}}},
			{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockToolResult, ToolResult: &ir.ToolResult{ToolUseID: "toolu_01WxYzAbCd", Content: []ir.Block{{Type: ir.BlockText, Text: "sunny"}}}}}},
		},
		Tools: []ir.Tool{{Name: name, Description: "search tool", Schema: schema, Strict: r237zpaBool(true)}},
	}
	raw, notes, err := le.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy: %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("unmarshal wire: %v", err)
	}
	tools := body["tools"].([]any)
	if len(tools) != 1 {
		t.Fatalf("tools len = %d, want 1", len(tools))
	}
	return tools[0].(map[string]any), notes
}

func TestR237ZPAStrictToolURLFormatKeepsStrict(t *testing.T) {
	schema := `{"type":"object","properties":{"q":{"type":"string","format":"url"}},"required":["q"]}`
	tw, _ := r237zpaEncodeTool(t, "web_fetch", schema)
	if tw["strict"] != true {
		t.Errorf("strict should be preserved after relaxing non-whitelist format into description, got wire tool %v", tw)
		return
	}
	isc := tw["input_schema"].(map[string]any)
	iscRaw, _ := json.Marshal(isc)
	q := isc["properties"].(map[string]any)["q"].(map[string]any)
	if _, hasFmt := q["format"]; hasFmt {
		t.Errorf("non-whitelist format must not remain in strict grammar input_schema: %v", q)
	}
	if d, _ := q["description"].(string); !strings.Contains(d, "url") {
		t.Errorf("relaxed format should be recorded in description, got %v", q["description"])
	}
	if isc["additionalProperties"] != false {
		t.Errorf("strict input_schema must be closed with additionalProperties:false, got %v", isc["additionalProperties"])
	}
	if reason := schemadialect.AnthropicStrictUnfitReason(iscRaw); reason != "" {
		t.Errorf("emitted strict input_schema still unfit for Anthropic grammar: %s", reason)
	}
}

func TestR237ZPAStrictToolLookaroundPatternKeepsStrict(t *testing.T) {
	schema := `{"type":"object","properties":{"code":{"type":"string","pattern":"^(?=.*[A-Z]).+$"}},"required":["code"]}`
	tw, _ := r237zpaEncodeTool(t, "check_code", schema)
	if tw["strict"] != true {
		t.Errorf("strict should be preserved after relaxing lookaround pattern into description, got wire tool %v", tw)
		return
	}
	isc := tw["input_schema"].(map[string]any)
	iscRaw, _ := json.Marshal(isc)
	codeProp := isc["properties"].(map[string]any)["code"].(map[string]any)
	if _, hasPat := codeProp["pattern"]; hasPat {
		t.Errorf("lookaround pattern must not remain in strict grammar input_schema: %v", codeProp)
	}
	if d, _ := codeProp["description"].(string); !strings.Contains(d, "pattern") {
		t.Errorf("relaxed pattern note should appear in description, got %v", codeProp["description"])
	}
	if isc["additionalProperties"] != false {
		t.Errorf("strict input_schema must have additionalProperties:false, got %v", isc["additionalProperties"])
	}
	if reason := schemadialect.AnthropicStrictUnfitReason(iscRaw); reason != "" {
		t.Errorf("emitted strict input_schema still unfit: %s", reason)
	}
}

func TestR237ZPAControlOpenAndWhitelistedStrictTools(t *testing.T) {
	openSchema := `{"type":"object","properties":{"a":{"type":"string"}},"additionalProperties":true}`
	twOpen, notes := r237zpaEncodeTool(t, "open_tool", openSchema)
	if _, has := twOpen["strict"]; has {
		t.Errorf("control open object strict tool must drop strict flag, got %v", twOpen)
	}
	if !bytes.Contains(mustJSON(t, twOpen["input_schema"]), []byte(`"additionalProperties":true`)) {
		t.Errorf("control open tool original schema must be preserved verbatim: %v", twOpen["input_schema"])
	}
	if !strings.Contains(strings.Join(notes, "\n"), `dropped strict flag on tool "open_tool"`) {
		t.Errorf("control missing strict-drop note: %v", notes)
	}

	uuidSchema := `{"type":"object","properties":{"id":{"type":"string","format":"uuid"}},"required":["id"]}`
	twUUID, _ := r237zpaEncodeTool(t, "uuid_tool", uuidSchema)
	if twUUID["strict"] != true {
		t.Fatalf("control whitelisted uuid format strict tool must keep strict: %v", twUUID)
	}
	idProp := twUUID["input_schema"].(map[string]any)["properties"].(map[string]any)["id"].(map[string]any)
	if idProp["format"] != "uuid" {
		t.Errorf("control whitelisted uuid format must stay in input_schema: %v", idProp)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
