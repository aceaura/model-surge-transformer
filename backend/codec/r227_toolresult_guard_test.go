package codec_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r227EncodeAnthropic(t *testing.T, msgs []ir.Message) (map[string]any, []string, []byte, *ir.Request) {
	t.Helper()
	out, ok := codec.Outbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("no anthropic outbound")
	}
	req := &ir.Request{Model: "claude-sonnet-4-5", MaxTokens: 128, Messages: msgs, Tools: []ir.Tool{{Name: "get_weather", Schema: `{"type":"object","properties":{"city":{"type":"string"}}}`}}}
	b, notes, err := out.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy err: %v", err)
	}
	plain, err := out.EncodeRequest(req)
	if err != nil {
		t.Fatalf("EncodeRequest err: %v", err)
	}
	if !bytes.Equal(plain, b) {
		t.Fatalf("EncodeRequest and EncodeRequestLossy differ")
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m, notes, b, req
}

func r227InnerToolResultContent(t *testing.T, m map[string]any) []any {
	t.Helper()
	msgs := m["messages"].([]any)
	last := msgs[len(msgs)-1].(map[string]any)
	content := last["content"].([]any)
	if len(content) != 1 {
		t.Fatalf("expected 1 outer block, got %v", content)
	}
	tr := content[0].(map[string]any)
	if tr["type"] != "tool_result" {
		t.Fatalf("expected tool_result outer block, got %v", tr)
	}
	inner, ok := tr["content"].([]any)
	if !ok {
		t.Fatalf("expected inner content array, got %T (%v)", tr["content"], tr["content"])
	}
	return inner
}

func r227ToolHistory(inner []ir.Block) []ir.Message {
	return []ir.Message{
		{Role: ir.RoleAssistant, Content: []ir.Block{{
			Type:    ir.BlockToolUse,
			ToolUse: &ir.ToolUse{ID: "toolu_1", Name: "get_weather", Input: `{"city":"SF"}`},
		}}},
		{Role: ir.RoleUser, Content: []ir.Block{{
			Type:       ir.BlockToolResult,
			ToolResult: &ir.ToolResult{ToolUseID: "toolu_1", Content: inner},
		}}},
	}
}

func TestR227AnthropicToolResultFiltersThinkingAndToolUse(t *testing.T) {
	msgs := r227ToolHistory([]ir.Block{
		{Type: ir.BlockThinking, Thinking: &ir.Thinking{Text: "let me think about weather", Signature: "sig1"}},
		{Type: ir.BlockText, Text: "sunny, 22C"},
		{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "toolu_nested", Name: "other_tool", Input: `{}`}},
		{Type: ir.BlockText, Text: "   \n "},
	})
	m, notes, _, req := r227EncodeAnthropic(t, msgs)
	inner := r227InnerToolResultContent(t, m)

	joined := ""
	for _, item := range inner {
		mm := item.(map[string]any)
		typ := mm["type"]
		if typ != "text" {
			t.Errorf("tool_result.content must only contain text for cleaned inputs, got type=%v block=%v", typ, mm)
		}
		if txt, ok := mm["text"].(string); ok {
			joined += txt + "\n"
		}
	}
	if !strings.Contains(joined, "sunny, 22C") {
		t.Errorf("legitimate tool output text lost: %v", inner)
	}
	if !strings.Contains(joined, "let me think about weather") {
		t.Errorf("non-redacted thinking text should be folded into text, not dropped: %v", inner)
	}
	if len(notes) == 0 {
		t.Errorf("expected loss notes for cleaned tool_result inner blocks")
	}
	// Caller IR must not be mutated and ShapeRequest must be idempotent.
	if len(req.Messages[1].Content[0].ToolResult.Content) != 4 {
		t.Errorf("caller IR mutated: %+v", req.Messages[1].Content[0].ToolResult.Content)
	}
}

// TestR227AnthropicToolResultShapeIdempotent runs ShapeRequest twice on a clone.
func TestR227AnthropicToolResultShapeIdempotent(t *testing.T) {
	msgs := r227ToolHistory([]ir.Block{
		{Type: ir.BlockThinking, Thinking: &ir.Thinking{Text: "trace text"}},
		{Type: ir.BlockText, Text: "result"},
		{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "toolu_x", Name: "t", Input: `{}`}},
	})
	req := &ir.Request{Model: "claude-sonnet-4-5", MaxTokens: 128, Messages: msgs, Tools: []ir.Tool{{Name: "get_weather", Schema: `{"type":"object","properties":{"city":{"type":"string"}}}`}}}
	out, _ := codec.Outbound(codec.ProtocolAnthropic)
	caps := out.Caps()
	n1 := codec.ShapeRequest(req, codec.ProtocolAnthropic, caps)
	snapshot, _ := json.Marshal(req)
	n2 := codec.ShapeRequest(req, codec.ProtocolAnthropic, caps)
	snapshot2, _ := json.Marshal(req)
	if !bytes.Equal(snapshot, snapshot2) {
		t.Fatalf("guard not idempotent: second pass changed IR")
	}
	if len(n2) != 0 {
		t.Errorf("second pass emitted duplicate notes: %v", n2)
	}
	if len(n1) == 0 {
		t.Errorf("first pass should report loss notes")
	}
}

func TestR227AnthropicToolResultRedactedAndBlankFallback(t *testing.T) {
	msgs := r227ToolHistory([]ir.Block{
		{Type: ir.BlockThinking, Thinking: &ir.Thinking{Redacted: true, RedactedData: "encrypted-blob"}},
		{Type: ir.BlockText, Text: " \n\t "},
	})
	m, _, _, _ := r227EncodeAnthropic(t, msgs)
	inner := r227InnerToolResultContent(t, m)
	if len(inner) != 1 {
		t.Fatalf("expected 1 fallback text block, got %v", inner)
	}
	mm := inner[0].(map[string]any)
	if mm["type"] != "text" || strings.TrimSpace(mm["text"].(string)) == "" {
		t.Fatalf("expected non-blank fallback text, got %v", mm)
	}
}

func TestR227AnthropicToolResultPositiveControlTextImage(t *testing.T) {
	png := "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
	msgs := r227ToolHistory([]ir.Block{
		{Type: ir.BlockText, Text: "chart attached"},
		{Type: ir.BlockImage, Media: &ir.Media{MediaType: "image/png", Data: png}},
	})
	m, notes, _, _ := r227EncodeAnthropic(t, msgs)
	inner := r227InnerToolResultContent(t, m)
	if len(inner) != 2 {
		t.Fatalf("positive control inner blocks must be preserved, got %v", inner)
	}
	if inner[0].(map[string]any)["type"] != "text" || inner[1].(map[string]any)["type"] != "image" {
		t.Fatalf("unexpected positive control block types: %v", inner)
	}
	if len(notes) != 0 {
		t.Fatalf("clean text+image tool_result must not emit notes, got %v", notes)
	}
}

func TestR227AnthropicToolResultPositiveControlAnthropicOpaque(t *testing.T) {
	raw := `{"type":"tool_reference","tool_name":"weather_lookup"}`
	msgs := r227ToolHistory([]ir.Block{
		{Type: ir.BlockOpaque, Opaque: &ir.Opaque{WireType: "tool_reference", From: "anthropic", Body: json.RawMessage(raw)}},
	})
	m, notes, _, _ := r227EncodeAnthropic(t, msgs)
	inner := r227InnerToolResultContent(t, m)
	if len(inner) != 1 || inner[0].(map[string]any)["type"] != "tool_reference" {
		t.Fatalf("same-family tool_reference opaque block must round-trip verbatim: %v", inner)
	}
	if len(notes) != 0 {
		t.Fatalf("opaque passthrough must not emit guard notes: %v", notes)
	}
}
