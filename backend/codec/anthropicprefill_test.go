package codec_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestAnthropicPrefillGateByModel(t *testing.T) {
	rejectModels := []string{
		"claude-sonnet-4-6", "claude-opus-4-6", "us.anthropic.claude-opus-4-6-20260205-v1:0",
		"anthropic/claude-sonnet-5", "claude-opus-4-7", "claude-sonnet-5.6", "claude-mythos-preview",
		"claude-fable-5-2",
	}
	for _, model := range rejectModels {
		req := &ir.Request{
			Model: model, MaxTokens: 512,
			Messages: []ir.Message{
				{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "write a poem"}}},
				{Role: ir.RoleAssistant, Content: []ir.Block{{Type: ir.BlockText, Text: "Here is a poem:"}}},
			},
		}
		m, notes := r67Encode(t, req)
		msgs := m["messages"].([]any)
		if msgs[len(msgs)-1].(map[string]any)["role"] != "user" {
			t.Errorf("%s: last message must be user after prefill gate, got %v", model, msgs[len(msgs)-1])
		}
		if strings.Contains(strings.Join(notes, "\n"), "prefill") == false {
			t.Errorf("%s: expected prefill loss note, got %v", model, notes)
		}
	}
	keepModels := []string{
		"claude-sonnet-4-5", "claude-opus-4-5", "claude-3-7-sonnet-latest", "claude-opus-4-20250514", "m", "user-model",
	}
	for _, model := range keepModels {
		req := &ir.Request{
			Model: model, MaxTokens: 512,
			Messages: []ir.Message{
				{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "write a poem"}}},
				{Role: ir.RoleAssistant, Content: []ir.Block{{Type: ir.BlockText, Text: "Here is a poem:"}}},
			},
		}
		m, _ := r67Encode(t, req)
		msgs := m["messages"].([]any)
		last := msgs[len(msgs)-1].(map[string]any)
		if last["role"] != "assistant" {
			t.Errorf("%s: prefill must be kept, got %v", model, msgs[len(msgs)-1])
		}
	}

	// 全 assistant 极端输入裁空后仍补最小 user 消息。
	m, _ := r67Encode(t, &ir.Request{Model: "claude-sonnet-4-6", MaxTokens: 512,
		Messages: []ir.Message{{Role: ir.RoleAssistant, Content: []ir.Block{{Type: ir.BlockText, Text: "prefill"}}}}})
	msgs := m["messages"].([]any)
	if len(msgs) == 0 || msgs[len(msgs)-1].(map[string]any)["role"] != "user" {
		t.Fatalf("empty after trim must be filled with user placeholder, got %v", msgs)
	}
}
