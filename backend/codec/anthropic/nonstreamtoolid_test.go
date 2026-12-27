package anthropic

import (
	"encoding/json"
	"testing"
)

func TestAnthropicNonStreamToolMissingIDGetsSynthID(t *testing.T) {
	body := []byte(`{
		"id": "msg_1", "type": "message", "role": "assistant", "model": "claude-test",
		"stop_reason": "tool_use",
		"content": [
			{"type": "tool_use", "name": "get_weather", "input": {"city": "SF"}},
			{"type": "tool_use", "name": "get_time", "input": {}},
			{"type": "tool_use", "id": "toolu_real", "name": "real_fn", "input": {}}
		],
		"usage": {"input_tokens": 10, "output_tokens": 5}
	}`)
	resp, err := DecodeResponse(body)
	if err != nil {
		t.Fatalf("DecodeResponse: %v", err)
	}
	var ids []string
	for _, b := range resp.Content {
		if b.ToolUse != nil {
			ids = append(ids, b.ToolUse.ID)
		}
	}
	if len(ids) != 3 {
		t.Fatalf("want 3 tool blocks, got %d", len(ids))
	}
	if ids[0] == "" || ids[1] == "" || ids[0] == ids[1] {
		t.Fatalf("missing IDs must be synthesized and distinct, got %v", ids)
	}
	if ids[2] != "toolu_real" {
		t.Fatalf("explicit id must stay verbatim, got %q", ids[2])
	}
	out, err := EncodeResponse(resp)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Content []map[string]any `json:"content"`
	}
	if err := json.Unmarshal(out, &wire); err != nil {
		t.Fatal(err)
	}
	for _, c := range wire.Content {
		if c["type"] == "tool_use" {
			if id, _ := c["id"].(string); id == "" {
				t.Fatalf("encoded anthropic tool_use has empty id: %s", out)
			}
		}
	}
}
