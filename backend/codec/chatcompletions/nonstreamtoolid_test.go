package chatcompletions

import (
	"encoding/json"
	"strings"
	"testing"

	anthropic "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
)

func TestNonStreamToolMissingIDAndNameFallback(t *testing.T) {
	body := []byte(`{
		"id": "chatcmpl-1",
		"object": "chat.completion",
		"created": 1700000000,
		"model": "gpt-test",
		"choices": [{
			"index": 0,
			"finish_reason": "tool_calls",
			"message": {
				"role": "assistant",
				"content": null,
				"tool_calls": [
					{"type": "function", "function": {"name": "get_weather", "arguments": "{\"city\":\"SF\"}"}},
					{"type": "function", "function": {"arguments": "{\"x\":1}"}},
					{"type": "function", "id": "call_real", "function": {"name": "real_fn", "arguments": "{}"}}
				]
			}
		}]
	}`)
	resp, err := DecodeResponse(body)
	if err != nil {
		t.Fatalf("DecodeResponse: %v", err)
	}
	var rawIDs []string
	for _, b := range resp.Content {
		if b.Type == "tool_use" && b.ToolUse != nil {
			rawIDs = append(rawIDs, b.ToolUse.ID)
		}
	}
	if len(rawIDs) != 3 {
		t.Fatalf("want 3 tool blocks, got %d", len(rawIDs))
	}
	if rawIDs[0] == "" || rawIDs[1] == "" {
		t.Fatalf("missing tool ids must be synthesized, got %q", rawIDs)
	}
	if rawIDs[0] == rawIDs[1] {
		t.Fatalf("synthesized ids within one response must differ: %q", rawIDs)
	}
	if rawIDs[2] != "call_real" {
		t.Fatalf("explicit id must stay verbatim, got %q", rawIDs[2])
	}
	for i, b := range resp.Content {
		if b.Type != "tool_use" || b.ToolUse == nil {
			continue
		}
		if i == 1 && b.ToolUse.Name != unknownToolName {
			t.Fatalf("missing non-custom tool name should fallback to %q, got %q", unknownToolName, b.ToolUse.Name)
		}
		if b.ToolUse.Name == "" {
			t.Fatalf("tool block %d has empty name", i)
		}
	}
	// Re-encode to Anthropic non-stream: every tool_use must carry non-empty id and name.
	ab, err := anthropic.EncodeResponse(resp)
	if err != nil {
		t.Fatalf("anthropic EncodeResponse: %v", err)
	}
	if strings.Contains(string(ab), `"id":""`) || strings.Contains(string(ab), `"name":""`) {
		t.Fatalf("anthropic encoded tool_use has empty id/name: %s", ab)
	}
	var am struct {
		Content []map[string]any `json:"content"`
	}
	if err := json.Unmarshal(ab, &am); err != nil {
		t.Fatalf("unmarshal anthropic body: %v", err)
	}
	// Legacy function_call without id also gets a non-empty synthesized id.
	legacy := []byte(`{
		"id": "chatcmpl-2",
		"object": "chat.completion",
		"created": 1700000000,
		"model": "gpt-test",
		"choices": [{
			"index": 0,
			"finish_reason": "function_call",
			"message": {"role": "assistant", "content": null, "function_call": {"name": "legacy_fn", "arguments": "{}"}}
		}]
	}`)
	lresp, err := DecodeResponse(legacy)
	if err != nil {
		t.Fatalf("legacy DecodeResponse: %v", err)
	}
	found := false
	for _, b := range lresp.Content {
		if b.Type == "tool_use" && b.ToolUse != nil {
			found = true
			if b.ToolUse.ID == "" {
				t.Fatalf("legacy function_call missing id must get synthesized id")
			}
			if b.ToolUse.Name != "legacy_fn" {
				t.Fatalf("legacy name must stay verbatim, got %q", b.ToolUse.Name)
			}
		}
	}
	if !found {
		t.Fatalf("legacy function_call produced no tool block")
	}
	// Different response IDs with missing tool id should not collide across turns.
	body2 := []byte(strings.Replace(string(body), "chatcmpl-1", "chatcmpl-other", 1))
	resp2, err := DecodeResponse(body2)
	if err != nil {
		t.Fatalf("DecodeResponse 2: %v", err)
	}
	var ids2 []string
	for _, b := range resp2.Content {
		if b.Type == "tool_use" && b.ToolUse != nil {
			ids2 = append(ids2, b.ToolUse.ID)
		}
	}
	if ids2[0] == rawIDs[0] {
		t.Fatalf("synthesized ids must differ across response IDs: %q vs %q", ids2[0], rawIDs[0])
	}
}
