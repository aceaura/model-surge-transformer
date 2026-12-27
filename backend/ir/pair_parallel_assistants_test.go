package ir

import (
	"testing"
)

func TestPairToolsMergesAdjacentAssistantToolCallsBeforeResults(t *testing.T) {
	r := &Request{
		Messages: []Message{
			{Role: RoleUser, Content: []Block{{Type: BlockText, Text: "hi"}}},
			{Role: RoleAssistant, Content: []Block{{Type: BlockToolUse, ToolUse: &ToolUse{ID: "t1", Name: "fa", Input: "{}"}}}},
			{Role: RoleAssistant, Content: []Block{{Type: BlockToolUse, ToolUse: &ToolUse{ID: "t2", Name: "fb", Input: "{}"}}}},
			{Role: RoleUser, Content: []Block{
				{Type: BlockToolResult, ToolResult: &ToolResult{ToolUseID: "t1", Content: []Block{{Type: BlockText, Text: "r1"}}}},
				{Type: BlockToolResult, ToolResult: &ToolResult{ToolUseID: "t2", Content: []Block{{Type: BlockText, Text: "r2"}}}},
			}},
		},
	}
	Sanitize(r)
	if len(r.Messages) != 3 {
		t.Fatalf("messages len = %d, want 3 (roles: %v)", len(r.Messages), []Role{r.Messages[0].Role, r.Messages[1].Role})
	}
	if r.Messages[1].Role != RoleAssistant {
		t.Fatalf("messages[1] role = %q, want assistant", r.Messages[1].Role)
	}
	var ids []string
	for _, b := range r.Messages[1].Content {
		if b.Type == BlockToolUse {
			ids = append(ids, b.ToolUse.ID)
		}
	}
	if len(ids) != 2 || ids[0] != "t1" || ids[1] != "t2" {
		t.Errorf("expected parallel tool_use [t1 t2] in one assistant turn, got %v", ids)
	}
	if r.Messages[2].Role != RoleUser {
		t.Errorf("messages[2] role = %q, want user", r.Messages[2].Role)
	}
	var resIDs []string
	for _, b := range r.Messages[2].Content {
		if b.Type == BlockToolResult {
			resIDs = append(resIDs, b.ToolResult.ToolUseID)
		}
	}
	if len(resIDs) != 2 || resIDs[0] != "t1" || resIDs[1] != "t2" {
		t.Errorf("expected tool_results [t1 t2] together after calls, got %v", resIDs)
	}
}
