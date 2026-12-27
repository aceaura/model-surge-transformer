package anthropic_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r182HasLossyPrefix(notes []string, sub string) bool {
	for _, n := range notes {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

func r182WireHasForbiddenKeyword(v any, onObject bool, hasAnyOf bool) string {
	m, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	isObj := m["type"] == "object" || m["properties"] != nil
	_, hasAny := m["anyOf"]
	for _, k := range []string{"nullable"} {
		if _, has := m[k]; has {
			return k
		}
	}
	for k := range m {
		if strings.HasPrefix(k, "x-") {
			return k
		}
	}
	for _, k := range []string{"example", "ge", "gt", "le", "lt", "multiple_of", "max_digits", "decimal_places"} {
		if _, has := m[k]; has && (onObject && isObj || hasAnyOf || hasAny) {
			return k
		}
	}
	for k, sub := range m {
		if k == "enum" || k == "const" || k == "default" {
			continue
		}
		if k == "properties" {
			if pm, ok := sub.(map[string]any); ok {
				for _, pv := range pm {
					if f := r182WireHasForbiddenKeyword(pv, true, false); f != "" {
						return f
					}
				}
				continue
			}
		}
		if arr, ok := sub.([]any); ok {
			for _, item := range arr {
				if f := r182WireHasForbiddenKeyword(item, false, false); f != "" {
					return f
				}
			}
			continue
		}
		if f := r182WireHasForbiddenKeyword(sub, false, false); f != "" {
			return f
		}
	}
	return ""
}

func TestR182RFAndStrictToolNonstandardCleaned(t *testing.T) {
	schema := `{"type":"object","nullable":false,"x-order":3,"properties":{"s":{"type":"string","nullable":true},"obj":{"type":"object","example":{"k":"v"},"ge":1,"multiple_of":2}},"required":["s"]}`
	for _, model := range []string{"claude-sonnet-5-6", "claude-sonnet-4-6"} {
		m, notes := encodeAnthropicWire(t, &ir.Request{
			Model: model, MaxTokens: 128,
			Messages:       []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
			Tools:          []ir.Tool{{Name: "f", Schema: schema, Strict: anthStrictPtr(true)}},
			ResponseFormat: &ir.ResponseFormat{Kind: ir.ResponseFormatSchema, Schema: schema},
		})
		if m["output_config"] == nil {
			t.Fatalf("%s: output_config should be kept after nonstandard cleanup: %v", model, notes)
		}
		gc := m["output_config"].(map[string]any)["format"].(map[string]any)["schema"]
		if f := r182WireHasForbiddenKeyword(gc, true, false); f != "" {
			t.Errorf("%s: rf schema leaked forbidden key %s", model, f)
		}
		tw := anthToolInputSchemas(m)[0]
		if tw["strict"] != true {
			t.Errorf("%s: tool strict should be kept, got %v", model, tw["strict"])
		}
		if f := r182WireHasForbiddenKeyword(tw["input_schema"], true, false); f != "" {
			t.Errorf("%s: tool input_schema leaked forbidden key %s", model, f)
		}
		if !r182HasLossyPrefix(notes, "replaced response_format schema") || !r182HasLossyPrefix(notes, "replaced tool schema") {
			t.Errorf("%s: expected loss notes, got %v", model, notes)
		}
	}
}

func TestR182UnfitRFAndToolDroppedOrUnstricted(t *testing.T) {
	cases := []struct{ name, schema string }{
		{"anyOf_sibling_type", `{"type":"object","properties":{"k":{"type":"string","anyOf":[{"type":"string"}]}}}`},
		{"oneOf_sibling_type_tool", `{"type":"object","properties":{"k":{"type":"string","oneOf":[{"type":"string"}]}}}`},
		{"allOf_ref", `{"type":"object","properties":{"x":{"allOf":[{"$ref":"#/$defs/B"},{"type":"object"}]}},"$defs":{"B":{"type":"object","properties":{"b":{"type":"string"}}}}}`},
		{"complex_enum", `{"type":"object","properties":{"v":{"enum":[{"a":1},{"a":2}]}}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, notes := encodeAnthropicWire(t, &ir.Request{
				Model: "claude-sonnet-4-6", MaxTokens: 128,
				Messages:       []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
				Tools:          []ir.Tool{{Name: "f", Schema: tc.schema, Strict: anthStrictPtr(true)}},
				ResponseFormat: &ir.ResponseFormat{Kind: ir.ResponseFormatSchema, Schema: tc.schema},
			})
			if oc, ok := m["output_config"].(map[string]any); ok {
				if _, hasFmt := oc["format"]; hasFmt {
					t.Errorf("rf with unfit structure %s must omit output_config.format: %v", tc.name, oc)
				}
			}
			tw := anthToolInputSchemas(m)[0]
			if _, hasStrict := tw["strict"]; hasStrict {
				t.Errorf("tool with unfit structure must drop strict: %v", tw)
			}
			if tw["input_schema"] == nil {
				t.Errorf("original tool input_schema must be kept: %v", tw)
			}
			if !r182HasLossyPrefix(notes, "dropped strict flag on tool") {
				t.Errorf("missing tool strict drop note: %v", notes)
			}
			diags := codec.DiagnosticsFromNotes(notes, codec.ProtocolChatCompletions, codec.ProtocolAnthropic, codec.Stage(""))
			if !codec.HasLoss(diags) {
				t.Errorf("expected HasLoss diagnostics: %v", notes)
			}
		})
	}
	_ = json.Marshal
}
