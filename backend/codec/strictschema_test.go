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

func TestStrictToolSchemaNormalizedOnlyForOpenAIStrict(t *testing.T) {
	strictTrue := true
	schema := `{"type":"object","properties":{"a":{"type":"string"},"b":{"type":"string"}},"required":["a"],"additionalProperties":true}`

	for _, target := range []string{codec.ProtocolChatCompletions, codec.ProtocolResponses} {
		t.Run(target, func(t *testing.T) {
			oc, ok := codec.Outbound(target)
			if !ok {
				t.Fatalf("outbound %s not registered", target)
			}
			req := &ir.Request{
				Model:    "gpt-4.1",
				Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
				Tools: []ir.Tool{
					{Name: "strict_fn", Schema: schema, Strict: &strictTrue},
					{Name: "loose_fn", Schema: schema},
				},
			}
			b, notes, err := oc.(codec.LossyEncoder).EncodeRequestLossy(req)
			if err != nil {
				t.Fatal(err)
			}
			var wire struct {
				Tools []struct {
					Type     string `json:"type"`
					Function *struct {
						Parameters json.RawMessage `json:"parameters"`
						Strict     bool            `json:"strict"`
					} `json:"function"`
					Parameters json.RawMessage `json:"parameters"`
					Strict     *bool           `json:"strict"`
				} `json:"tools"`
			}
			if err := json.Unmarshal(b, &wire); err != nil {
				t.Fatal(err)
			}
			if len(wire.Tools) != 2 {
				t.Fatalf("tools=%d want 2", len(wire.Tools))
			}
			var s0, s1 map[string]any
			if wire.Tools[0].Function != nil {
				if err := json.Unmarshal(wire.Tools[0].Function.Parameters, &s0); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(wire.Tools[1].Function.Parameters, &s1); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := json.Unmarshal(wire.Tools[0].Parameters, &s0); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(wire.Tools[1].Parameters, &s1); err != nil {
					t.Fatal(err)
				}
			}
			if s0["additionalProperties"] != false || len(s0["required"].([]any)) != 2 {
				t.Errorf("strict tool not normalized: %v", s0)
			}
			optA := s0["properties"].(map[string]any)["b"].(map[string]any)
			if _, isList := optA["type"].([]any); !isList {
				t.Errorf("optional b not widened to nullable: %v", optA)
			}
			// 非 strict 工具保持原样
			if s1["additionalProperties"] != true || len(s1["required"].([]any)) != 1 {
				t.Errorf("non-strict tool altered: %v", s1)
			}
			// 只有显式 additionalProperties:true 被收窄才报一条 loss
			joined := strings.Join(notes, "\n")
			if !strings.Contains(joined, "additionalProperties") {
				t.Errorf("expected loss note for narrowing explicit additionalProperties, notes=%v", notes)
			}
		})
	}
}

func TestStrictToolSchemaNotAppliedToOtherTargets(t *testing.T) {
	strictTrue := true
	schema := `{"type":"object","properties":{"a":{"type":"string"}}}`
	for _, target := range []string{codec.ProtocolAnthropic, codec.ProtocolGemini} {
		t.Run(target, func(t *testing.T) {
			oc, ok := codec.Outbound(target)
			if !ok {
				t.Fatalf("outbound %s not registered", target)
			}
			req := &ir.Request{
				Model:    "m",
				Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
				Tools:    []ir.Tool{{Name: "f", Schema: schema, Strict: &strictTrue}},
			}
			b, err := oc.EncodeRequest(req)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(b), `"additionalProperties":false`) && target == codec.ProtocolGemini {
				t.Errorf("gemini tool unexpectedly went through OpenAI strict pass: %s", b)
			}
		})
	}
}
