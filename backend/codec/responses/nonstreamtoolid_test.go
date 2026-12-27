package responses

import (
	"testing"

	anthropic "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	chat "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
)

func TestResponsesNonStreamMissingCallAndItemIDGetsSynthID(t *testing.T) {
	body := []byte(`{
		"id": "resp_n1",
		"object": "response",
		"created_at": 1700000000,
		"status": "completed",
		"model": "gpt-test",
		"output": [
			{"type": "function_call", "name": "get_weather", "arguments": "{\"city\":\"SF\"}"},
			{"type": "function_call", "name": "get_time", "arguments": "{}"},
			{"type": "function_call", "call_id": "call_real", "id": "fc_real", "name": "real_fn", "arguments": "{}"}
		]
	}`)
	resp, err := DecodeResponse(body)
	if err != nil {
		t.Fatalf("DecodeResponse: %v", err)
	}
	var ids []string
	var itemIDs []string
	for _, b := range resp.Content {
		if b.ToolUse != nil {
			ids = append(ids, b.ToolUse.ID)
			itemIDs = append(itemIDs, b.ToolUse.ItemID)
		}
	}
	if len(ids) != 3 {
		t.Fatalf("want 3 tool blocks, got %d", len(ids))
	}
	if ids[0] == "" || ids[1] == "" || ids[0] == ids[1] {
		t.Fatalf("missing tool IDs must be synthesized and distinct, got %v", ids)
	}
	if ids[2] != "call_real" {
		t.Fatalf("explicit call_id must stay verbatim, got %q", ids[2])
	}
	if itemIDs[0] != "" || itemIDs[1] != "" || itemIDs[2] != "fc_real" {
		t.Fatalf("wire item id must NOT be invented (itemid lock): got %v", itemIDs)
	}
	// Re-encode to Anthropic and Chat non-stream: tool ids must be non-empty and pairable.
	if _, err := anthropic.EncodeResponse(resp); err != nil {
		t.Fatalf("anthropic EncodeResponse: %v", err)
	}
	ab, err := anthropic.EncodeResponse(resp)
	if err != nil {
		t.Fatal(err)
	}
	dec, err := anthropic.DecodeResponse(ab)
	if err != nil {
		t.Fatal(err)
	}
	var anthIDs []string
	for _, b := range dec.Content {
		if b.ToolUse != nil {
			anthIDs = append(anthIDs, b.ToolUse.ID)
		}
	}
	if len(anthIDs) != 3 || anthIDs[0] == "" || anthIDs[1] == "" {
		t.Fatalf("anthropic roundtrip lost non-empty tool ids: %v (raw %s)", anthIDs, ab)
	}
	cb, err := chat.EncodeResponse(resp)
	if err != nil {
		t.Fatal(err)
	}
	cdec, err := chat.DecodeResponse(cb)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, b := range cdec.Content {
		if b.ToolUse != nil {
			n++
			if b.ToolUse.ID == "" {
				t.Fatalf("chat roundtrip tool id empty: %s", cb)
			}
		}
	}
	if n != 3 {
		t.Fatalf("chat roundtrip want 3 tool blocks, got %d", n)
	}
}
