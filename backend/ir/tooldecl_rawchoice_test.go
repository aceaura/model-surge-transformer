package ir

import (
	"bytes"
	"encoding/json"
	"testing"
)

// 工具名被 IR 治理改名（如冒号 "ns:run" → "ns_run"）时，ToolChoice.Raw 里的
// "name" 必须同步改写：Responses 等编码器对 RawFamily==本族的 Raw 优先逐字回写，
// 否则会把已不存在的旧工具名发到上游 tool_choice。
func TestSanitizeToolNameSyncsToolChoiceRawName(t *testing.T) {
	sharedRaw := json.RawMessage(`{"type":"function","name":"ns:run"}`)
	sibling := &Request{ToolChoice: &ToolChoice{Raw: sharedRaw, RawFamily: "responses"}}
	req := &Request{
		Tools: []Tool{{Name: "ns:run", Schema: `{"type":"object"}`}},
		ToolChoice: &ToolChoice{
			Mode: "tool", Name: "ns:run",
			Raw: sharedRaw, RawFamily: "responses",
		},
	}
	Sanitize(req)

	if req.ToolChoice.Name != "ns_run" || req.Tools[0].Name != "ns_run" {
		t.Fatalf("structured names not rewritten: tool=%q tc=%q", req.Tools[0].Name, req.ToolChoice.Name)
	}
	var got map[string]any
	if err := json.Unmarshal(req.ToolChoice.Raw, &got); err != nil {
		t.Fatalf("raw unmarshal: %v", err)
	}
	if got["name"] != "ns_run" || got["type"] != "function" {
		t.Fatalf("Raw name not synced with rewritten tool: %s", req.ToolChoice.Raw)
	}
	// 不可变惯例：不得原地改写可能被 Clone 共享的底稿字节。
	if string(sibling.ToolChoice.Raw) != `{"type":"function","name":"ns:run"}` {
		t.Fatalf("shared Raw backing bytes mutated in place: %s", sibling.ToolChoice.Raw)
	}
}

// Raw 指向的是未改名的工具时，不应无意义重排/改写原文。
func TestSanitizeToolNameLeavesUnrelatedToolChoiceRawUntouched(t *testing.T) {
	raw := json.RawMessage(`{"type":"function","name":"keep_me"}`)
	req := &Request{
		Tools: []Tool{{Name: "ns:run", Schema: `{"type":"object"}`}},
		ToolChoice: &ToolChoice{
			Mode: "tool", Name: "keep_me",
			Raw: raw, RawFamily: "responses",
		},
	}
	Sanitize(req)
	if !bytes.Equal(req.ToolChoice.Raw, raw) {
		t.Fatalf("unrelated Raw modified: %s", req.ToolChoice.Raw)
	}
}
