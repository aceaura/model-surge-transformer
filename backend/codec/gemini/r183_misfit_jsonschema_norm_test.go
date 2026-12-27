package gemini_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r183HasAllOf(v any) bool {
	switch t := v.(type) {
	case map[string]any:
		if _, ok := t["allOf"]; ok {
			return true
		}
		for k, sub := range t {
			if k == "default" || k == "const" || k == "enum" {
				continue
			}
			if r183HasAllOf(sub) {
				return true
			}
		}
	case []any:
		for _, sub := range t {
			if r183HasAllOf(sub) {
				return true
			}
		}
	}
	return false
}

func r183HasLossNotes(t *testing.T, notes []string) bool {
	t.Helper()
	diags := codec.DiagnosticsFromNotes(notes, "chat_completions", codec.ProtocolGemini, codec.Stage(""))
	return codec.HasLoss(diags)
}

func TestR183MisfitAllOfRemovedAndLossNoted(t *testing.T) {
	schema := `{"$defs":{"Name":{"type":"object","properties":{"first":{"type":"string"}},"required":["first"]}},"allOf":[{"$ref":"#/$defs/Name"}],"type":"object","properties":{"extra":{"type":"string"}},"required":["extra"]}`
	m, notes := encodeWithModel(t, "gemini-2.5-flash", nil, &ir.ResponseFormat{Kind: ir.ResponseFormatSchema, Schema: schema})
	gc := geminiGenCfg(m)
	if gc["responseSchema"] != nil {
		t.Errorf("responseSchema must stay omitted on misfit: %v", gc)
	}
	if gc["responseMimeType"] != "application/json" {
		t.Errorf("responseMimeType: %v", gc)
	}
	rjs := gc["responseJsonSchema"].(map[string]any)
	if r183HasAllOf(rjs) {
		t.Errorf("allOf must be removed from responseJsonSchema: %v", rjs)
	}
	if rjs["$defs"] == nil || rjs["properties"].(map[string]any)["extra"] == nil {
		t.Errorf("$defs and properties must be preserved: %v", rjs)
	}
	if !strings.Contains(strings.Join(notes, "\n"), "dropped response_format.schema") || !r183HasLossNotes(t, notes) {
		t.Errorf("expected SeverityLoss note for dropped allOf, got %v", notes)
	}
}

func TestR183MisfitOneOfFoldedAndLossNoted(t *testing.T) {
	schema := `{"oneOf":[{"type":"object","properties":{"a":{"type":"string"}},"required":["a"]},{"type":"object","properties":{"b":{"type":"string"}},"required":["b"]}]}`
	m, notes := encodeWithModel(t, "gemini-3-pro-preview", nil, &ir.ResponseFormat{Kind: ir.ResponseFormatSchema, Schema: schema})
	rjs := geminiGenCfg(m)["responseJsonSchema"].(map[string]any)
	if _, has := rjs["oneOf"]; has {
		t.Errorf("oneOf must be folded to anyOf: %v", rjs)
	}
	if arr, ok := rjs["anyOf"].([]any); !ok || len(arr) != 2 {
		t.Errorf("anyOf must have 2 branches: %v", rjs)
	}
	if !strings.Contains(strings.Join(notes, "\n"), "replaced response_format.schema oneOf") || !r183HasLossNotes(t, notes) {
		t.Errorf("expected SeverityLoss note for oneOf non-exclusivity, got %v", notes)
	}
}

func TestR183MisfitAnyOfSiblingTypeLossNote(t *testing.T) {
	schema := `{"$defs":{"X":{"type":"string"}},"anyOf":[{"required":["a"]},{"properties":{"b":{"type":"integer"}}}],"type":"object","properties":{"a":{"$ref":"#/$defs/X"}}}`
	m, notes := encodeWithModel(t, "gemini-2.5-flash", nil, &ir.ResponseFormat{Kind: ir.ResponseFormatSchema, Schema: schema})
	rjs := geminiGenCfg(m)["responseJsonSchema"].(map[string]any)
	if rjs["anyOf"] == nil {
		t.Errorf("anyOf should remain on wire (conservative bottom-line): %v", rjs)
	}
	joined := strings.Join(notes, "\n")
	if !strings.Contains(joined, "dropped response_format.schema") || !strings.Contains(joined, "anyOf") || !r183HasLossNotes(t, notes) {
		t.Errorf("expected SeverityLoss note for ignored anyOf with sibling type, got %v", notes)
	}
}

func TestR183PureNormAndToolSafety(t *testing.T) {
	// default/const 数据内名为 allOf 的键不能误删；properties 深层 allOf 要处理
	schema := `{"type":"object","default":{"allOf":"data"},"const":{"allOf":"c"},"properties":{"x":{"type":"object","allOf":[{"type":"object"}]}}}`
	mw0, _ := encodeWithModel(t, "gemini-2.5-flash", nil, &ir.ResponseFormat{Kind: ir.ResponseFormatSchema, Schema: schema})
	rjs0 := geminiGenCfg(mw0)["responseJsonSchema"].(map[string]any)
	if rjs0["default"].(map[string]any)["allOf"] != "data" || rjs0["const"].(map[string]any)["allOf"] != "c" {
		t.Errorf("default/const data corrupted: %v", rjs0)
	}
	if _, has := rjs0["properties"].(map[string]any)["x"].(map[string]any)["allOf"]; has {
		t.Errorf("nested properties allOf must be removed: %v", rjs0)
	}

	// 工具槽锁：含 oneOf 的 misfit 工具仍原样走 parametersJsonSchema 且无 tool schema 注记
	toolSchema := `{"oneOf":[{"type":"object","properties":{"a":{"type":"string"}}},{"type":"object","properties":{"b":{"type":"integer"}}}]}`
	mw, tnotes := encodeWithModel(t, "gemini-2.5-flash", []ir.Tool{{Name: "choose", Schema: toolSchema}}, nil)
	decls := mw["tools"].([]any)[0].(map[string]any)["functionDeclarations"].([]any)
	pjs := decls[0].(map[string]any)["parametersJsonSchema"].(map[string]any)
	if pjs["oneOf"] == nil {
		t.Errorf("tool parametersJsonSchema oneOf must stay untouched: %v", pjs)
	}
	if strings.Contains(strings.Join(tnotes, "\n"), "tool schema") {
		t.Errorf("tool must not gain schema loss notes: %v", tnotes)
	}
}
