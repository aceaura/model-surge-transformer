package chatcompletions

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
	responses "github.com/aceaura/model-surge-transformer/backend/codec/responses"
)

func TestChatCustomToolResultBackfillsCustomKind(t *testing.T) {
	src := []byte(`{
		"model": "gpt-test",
		"tools": [{"type": "custom", "custom": {"name": "grep", "description": "search"}}],
		"messages": [
			{"role": "user", "content": "find"},
			{"role": "assistant", "tool_calls": [
				{"id": "call_c1", "type": "custom", "custom": {"name": "grep", "input": "自由文本"}},
				{"id": "call_f1", "type": "function", "function": {"name": "fn", "arguments": "{}"}}
			]},
			{"role": "tool", "tool_call_id": "call_c1", "content": "line 1"},
			{"role": "tool", "tool_call_id": "call_f1", "content": "{}"}
		]
	}`)
	req, err := DecodeRequest(src)
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	var customRes, fnRes int
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.Type != ir.BlockToolResult || b.ToolResult == nil {
				continue
			}
			switch b.ToolResult.ToolUseID {
			case "call_c1":
				customRes++
				if b.ToolResult.Kind != ir.ToolCustom {
					t.Fatalf("custom tool result Kind = %q, want %q", b.ToolResult.Kind, ir.ToolCustom)
				}
			case "call_f1":
				fnRes++
				if b.ToolResult.Kind == ir.ToolCustom {
					t.Fatalf("function tool result must not become ToolCustom")
				}
			}
		}
	}
	if customRes != 1 || fnRes != 1 {
		t.Fatalf("expected 1 custom and 1 function result, got %d/%d", customRes, fnRes)
	}

	rb, err := responses.EncodeRequest(req)
	if err != nil {
		t.Fatalf("responses EncodeRequest: %v", err)
	}
	var wire struct {
		Input []map[string]any `json:"input"`
	}
	if err := json.Unmarshal(rb, &wire); err != nil {
		t.Fatal(err)
	}
	foundCustomOut := false
	for _, item := range wire.Input {
		typ, _ := item["type"].(string)
		switch typ {
		case "custom_tool_call", "custom_tool_call_output":
			if item["call_id"] != "call_c1" {
				t.Fatalf("unexpected custom item: %v", item)
			}
			if typ == "custom_tool_call_output" {
				foundCustomOut = true
			}
		case "function_call_output":
			if item["call_id"] != "call_f1" {
				t.Fatalf("only call_f1 may be function_call_output, got %v", item)
			}
		}
	}
	if !foundCustomOut {
		t.Fatalf("missing custom_tool_call_output in %s", rb)
	}

	// Chat same-family write-back keeps role:"tool" shape.
	cb, err := EncodeRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	var cw struct {
		Messages []map[string]any `json:"messages"`
	}
	json.Unmarshal(cb, &cw)
	toolRoles := 0
	for _, m := range cw.Messages {
		if m["role"] == "tool" {
			toolRoles++
		}
	}
	if toolRoles != 2 {
		t.Fatalf("chat same-family must keep 2 tool messages, got %d (%s)", toolRoles, cb)
	}
}
