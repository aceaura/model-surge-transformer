package ir

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestSanitizeToolNameSyncsNestedCustomChoiceRawName(t *testing.T) {
	sharedRaw := json.RawMessage(`{"type":"custom","custom":{"name":"ns:run"}}`)
	sibling := &Request{ToolChoice: &ToolChoice{Raw: sharedRaw, RawFamily: "chat_completions"}}
	req := &Request{
		Tools: []Tool{{Name: "ns:run", Schema: `{"type":"object"}`}},
		ToolChoice: &ToolChoice{
			Mode: ToolChoiceTool, Name: "ns:run",
			Raw: sharedRaw, RawFamily: "chat_completions",
		},
	}
	Sanitize(req)

	var got map[string]any
	if err := json.Unmarshal(req.ToolChoice.Raw, &got); err != nil {
		t.Fatalf("raw unmarshal: %v", err)
	}
	cobj, ok := got["custom"].(map[string]any)
	if !ok || cobj["name"] != "ns_run" {
		t.Fatalf("nested custom.name not synced: %s", req.ToolChoice.Raw)
	}
	if string(sibling.ToolChoice.Raw) != `{"type":"custom","custom":{"name":"ns:run"}}` {
		t.Fatalf("shared Raw backing bytes mutated in place: %s", sibling.ToolChoice.Raw)
	}
}

func TestSanitizeToolNameLeavesUnrelatedNestedCustomRawUntouched(t *testing.T) {
	raw := json.RawMessage(`{"type":"custom","custom":{"name":"keep_me"}}`)
	req := &Request{
		Tools: []Tool{{Name: "ns:run", Schema: `{"type":"object"}`}},
		ToolChoice: &ToolChoice{
			Mode: ToolChoiceTool, Name: "keep_me",
			Raw: raw, RawFamily: "chat_completions",
		},
	}
	Sanitize(req)
	if !bytes.Equal(req.ToolChoice.Raw, raw) {
		t.Fatalf("unrelated nested custom Raw modified: %s", req.ToolChoice.Raw)
	}
}
