package codec_test

import (
	"strings"
	"testing"

	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestAnthropicTrailingThinkingAppendsUser(t *testing.T) {
	req := &ir.Request{
		Model:     "claude-sonnet-4-5",
		MaxTokens: 4096,
		Thinking:  &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), BudgetTokens: 2048},
		Messages: []ir.Message{
			{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}},
			{Role: ir.RoleAssistant, Content: []ir.Block{
				{Type: ir.BlockThinking, Thinking: &ir.Thinking{Text: "cut off reasoning", Signature: ""}},
			}},
		},
	}
	m, _ := r67Encode(t, req)
	msgs := m["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("expected appended user message (3 messages), got %d: %v", len(msgs), msgs)
	}
	last := msgs[2].(map[string]any)
	if last["role"] != "user" {
		t.Fatalf("last message must be user, got %v", last)
	}
	parts := last["content"].([]any)
	if len(parts) == 0 || parts[0].(map[string]any)["type"] != "text" || strings.TrimSpace(parts[0].(map[string]any)["text"].(string)) == "" {
		t.Fatalf("appended user message must have non-blank text: %v", parts)
	}
	prev := msgs[1].(map[string]any)["content"].([]any)
	hasThink := false
	for _, p := range prev {
		pm := p.(map[string]any)
		if pm["type"] == "thinking" {
			hasThink = true
			if _, ok := pm["signature"]; !ok {
				t.Fatalf("thinking block lost signature key: %v", pm)
			}
		}
	}
	if !hasThink {
		t.Fatalf("original trailing thinking block must be preserved: %v", prev)
	}

	// 末条 assistant 以 text 收尾不追加；末条已是 user 不追加。
	for _, msgsIn := range [][]ir.Message{
		{
			{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}},
			{Role: ir.RoleAssistant, Content: []ir.Block{
				{Type: ir.BlockThinking, Thinking: &ir.Thinking{Text: "t", Signature: "s"}},
				{Type: ir.BlockText, Text: "ok"},
			}},
		},
		{
			{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "q"}}},
			{Role: ir.RoleAssistant, Content: []ir.Block{{Type: ir.BlockThinking, Thinking: &ir.Thinking{Text: "t"}}}},
			{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "next"}}},
		},
	} {
		m2, _ := r67Encode(t, &ir.Request{Model: "claude-sonnet-4-5", MaxTokens: 4096, Messages: msgsIn})
		if got := len(m2["messages"].([]any)); got != len(msgsIn) {
			t.Fatalf("must not append when not ending with thinking: got %d want %d", got, len(msgsIn))
		}
	}
}
