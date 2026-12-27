package codec_test

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func extractToolParamSchema(t *testing.T, body []byte, target string) map[string]any {
	t.Helper()
	var wire struct {
		Tools []map[string]any `json:"tools"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		t.Fatal(err)
	}
	if len(wire.Tools) == 0 {
		t.Fatalf("no tools in %s body: %s", target, body)
	}
	first := wire.Tools[0]
	if target == codec.ProtocolGemini {
		decls := first["functionDeclarations"].([]any)
		return decls[0].(map[string]any)["parameters"].(map[string]any)
	}
	if target == codec.ProtocolAnthropic {
		s, ok := first["input_schema"].(map[string]any)
		if !ok {
			t.Fatalf("anthropic input_schema missing: %v", first)
		}
		return s
	}
	if fn, ok := first["function"].(map[string]any); ok {
		return fn["parameters"].(map[string]any)
	}
	return first["parameters"].(map[string]any)
}

func TestRootCompositionFlattenedForChatAndAnthropicOnly(t *testing.T) {
	schema := `{"anyOf":[{"type":"object","properties":{"kind":{"type":"string"},"a":{"type":"integer"}},"required":["kind","a"]},{"type":"object","properties":{"kind":{"type":"string"},"b":{"type":"boolean"}},"required":["kind","b"]}]}`
	for _, target := range []string{
		codec.ProtocolChatCompletions, codec.ProtocolAnthropic,
		codec.ProtocolResponses, codec.ProtocolGemini,
	} {
		t.Run(target, func(t *testing.T) {
			oc, ok := codec.Outbound(target)
			if !ok {
				t.Fatal("missing outbound")
			}
			req := &ir.Request{
				Model:    "m",
				Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
				Tools:    []ir.Tool{{Name: "f", Schema: schema}},
			}
			body, notes, err := oc.(codec.LossyEncoder).EncodeRequestLossy(req)
			if err != nil {
				t.Fatal(err)
			}
			params := extractToolParamSchema(t, body, target)
			_, hasAnyOf := params["anyOf"]
			switch target {
			case codec.ProtocolChatCompletions, codec.ProtocolAnthropic:
				if hasAnyOf || params["type"] != "object" {
					t.Errorf("%s root anyOf not flattened: %v", target, params)
				}
				props := params["properties"].(map[string]any)
				if len(props) != 3 {
					t.Errorf("union properties want 3, got %v", props)
				}
				reqList := params["required"].([]any)
				if len(reqList) != 1 || reqList[0] != "kind" {
					t.Errorf("required intersection want [kind], got %v", reqList)
				}
			default:
				if !hasAnyOf {
					t.Errorf("%s should keep root anyOf untouched: %v", target, params)
				}
			}
			_ = notes
		})
	}
}
