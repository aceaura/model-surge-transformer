package anthropic

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestAnthropicUserThinkingDemotedToText(t *testing.T) {
	req := &ir.Request{
		Model: "claude-sonnet-4-5",
		Messages: []ir.Message{
			{Role: ir.RoleUser, Content: []ir.Block{
				{Type: ir.BlockThinking, Thinking: &ir.Thinking{Text: "plan"}},
				{Type: ir.BlockThinking, Thinking: &ir.Thinking{Text: "   "}},
				{Type: ir.BlockText, Text: "hi"},
			}},
			{Role: ir.RoleAssistant, Content: []ir.Block{
				{Type: ir.BlockThinking, Thinking: &ir.Thinking{Text: "reasoning", Signature: "sig"}},
				{Type: ir.BlockText, Text: "answer"},
			}},
		},
	}
	body, err := (outboundCodec{}).EncodeRequest(req)
	if err != nil {
		t.Fatalf("EncodeRequest: %v", err)
	}
	var w struct {
		Messages []struct {
			Role    string `json:"role"`
			Content []struct {
				Type     string `json:"type"`
				Text     string `json:"text"`
				Thinking string `json:"thinking"`
			} `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &w); err != nil {
		t.Fatal(err)
	}
	if len(w.Messages) != 2 {
		t.Fatalf("want 2 messages, got %d: %s", len(w.Messages), body)
	}
	for _, c := range w.Messages[0].Content {
		if c.Type == "thinking" {
			t.Fatalf("user message must not contain thinking block: %s", body)
		}
		if c.Type == "text" && c.Text == "" {
			t.Fatalf("demoted empty thinking must not become empty text block: %s", body)
		}
	}
	if len(w.Messages[0].Content) != 2 || w.Messages[0].Content[0].Text != "plan" || w.Messages[0].Content[1].Text != "hi" {
		t.Fatalf("user content should be text 'plan','hi', got %+v", w.Messages[0].Content)
	}
	// Control: assistant thinking block stays thinking.
	foundThinking := false
	for _, c := range w.Messages[1].Content {
		if c.Type == "thinking" && c.Thinking == "reasoning" {
			foundThinking = true
		}
	}
	if !foundThinking {
		t.Fatalf("assistant thinking block must remain thinking: %s", body)
	}
}
