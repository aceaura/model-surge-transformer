package codec

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r180Bool(b bool) *bool { return &b }

func TestR180OpenAIResponseFormatStrictNormalized(t *testing.T) {
	schema := `{"type":"object","properties":{"a":{"type":"string"},"b":{"type":"string","default":null},"c":{"$ref":"#/$defs/C","description":"see C"}},"required":["a"],"$defs":{"C":{"type":"object","properties":{"x":{"type":"string"}},"required":["x"]}}}`
	req := &ir.Request{Model: "m", ResponseFormat: &ir.ResponseFormat{Kind: ir.ResponseFormatSchema, Name: "Person", Schema: schema, Strict: r180Bool(true)}}
	origSchema := req.ResponseFormat.Schema
	oc, _ := Outbound(ProtocolChatCompletions)
	notes := ShapeRequest(req, ProtocolChatCompletions, oc.Caps())

	if req.ResponseFormat.Strict == nil || !*req.ResponseFormat.Strict {
		t.Errorf("strict flag changed: %v", req.ResponseFormat.Strict)
	}
	if req.ResponseFormat.Schema == origSchema {
		t.Fatalf("strict response_format schema unchanged: %s", req.ResponseFormat.Schema)
	}
	var s map[string]any
	if err := json.Unmarshal([]byte(req.ResponseFormat.Schema), &s); err != nil {
		t.Fatal(err)
	}
	if s["additionalProperties"] != false {
		t.Errorf("root additionalProperties != false: %v", s["additionalProperties"])
	}
	if len(s["required"].([]any)) != 3 {
		t.Errorf("required should have 3 keys: %v", s["required"])
	}
	props := s["properties"].(map[string]any)
	b := props["b"].(map[string]any)
	if _, hasDef := b["default"]; hasDef {
		t.Errorf("default should be stripped in strict: %v", b)
	}
	if b["type"].([]any)[1] != "null" {
		t.Errorf("b should become nullable: %v", b)
	}
	c := props["c"].(map[string]any)
	if _, hasRef := c["$ref"]; hasRef {
		t.Errorf("c sibling $ref should be inlined/expanded: %v", c)
	}
	defs := s["$defs"].(map[string]any)
	if defs["C"].(map[string]any)["additionalProperties"] != false {
		t.Errorf("$defs.C additionalProperties != false: %v", defs["C"])
	}
	// 可选放宽为 nullable 属无损改写：不应产生 loss 前缀注记
	for _, n := range notes {
		if strings.HasPrefix(n, "dropped response_format schema") || strings.HasPrefix(n, "replaced response_format schema") {
			t.Errorf("unexpected loss note for nullable widening: %s", n)
		}
	}
}

func TestR180AnthropicStyleStrictToResponsesAndChatLossy(t *testing.T) {
	schema := `{"type":"object","properties":{"a":{"type":"string"},"b":{"type":"integer"}},"required":["a"]}`
	for _, p := range []string{ProtocolChatCompletions, ProtocolResponses} {
		req := &ir.Request{Model: "m", ResponseFormat: &ir.ResponseFormat{Kind: ir.ResponseFormatSchema, Schema: schema, Strict: r180Bool(true)}}
		oc, _ := Outbound(p)
		_ = ShapeRequest(req, p, oc.Caps())
		var s map[string]any
		if err := json.Unmarshal([]byte(req.ResponseFormat.Schema), &s); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		if s["additionalProperties"] != false || len(s["required"].([]any)) != 2 {
			t.Errorf("%s strict schema not normalized: %s", p, req.ResponseFormat.Schema)
		}
	}
}

func TestR180OpenAIResponseFormatRegexSanitizedEvenNonStrict(t *testing.T) {
	for _, strictVal := range []*bool{r180Bool(false), nil} {
		schema := `{"type":"object","additionalProperties":false,"properties":{"p":{"type":"string","pattern":"\\p{L}+"},"q":{"type":"string","pattern":"(?<year>\\d{4})"},"n":{"type":"number","exclusiveMinimum":true}},"required":["p","q","n"]}`
		req := &ir.Request{Model: "m", ResponseFormat: &ir.ResponseFormat{Kind: ir.ResponseFormatSchema, Name: "S", Schema: schema, Strict: strictVal}}
		oc, _ := Outbound(ProtocolChatCompletions)
		notes := ShapeRequest(req, ProtocolChatCompletions, oc.Caps())
		if strings.Contains(req.ResponseFormat.Schema, "pattern") || strings.Contains(req.ResponseFormat.Schema, "exclusiveMinimum") {
			t.Errorf("rejected regex/exclusiveMinimum survived: %s", req.ResponseFormat.Schema)
		}
		joined := strings.Join(notes, "\n")
		if !strings.Contains(joined, "dropped response_format schema") {
			t.Errorf("expected loss note for dropped regex/bool exclusive, got %v", notes)
		}
		if strings.Contains(joined, "StrictOpenAI") {
			t.Errorf("non-strict should not run strictOpenAI: %v", notes)
		}
	}
}

func TestR180CompliantStrictSchemaByteStableNoNote(t *testing.T) {
	schema := `{"type":"object","additionalProperties":false,"properties":{"a":{"type":"string"}},"required":["a"]}`
	req := &ir.Request{Model: "m", ResponseFormat: &ir.ResponseFormat{Kind: ir.ResponseFormatSchema, Name: "S", Schema: schema, Strict: r180Bool(true)}}
	oc, _ := Outbound(ProtocolChatCompletions)
	notes := ShapeRequest(req, ProtocolChatCompletions, oc.Caps())
	for _, n := range notes {
		if strings.Contains(n, "response_format schema") {
			t.Errorf("unexpected note on compliant schema: %s", n)
		}
	}
}
