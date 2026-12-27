package ir

import "testing"

// 空 id 的 tool_use 从不进 indexTools 的 uses，对应空 ToolUseID 结果先被
// demoteOrphans 降级为文本；随后 dropUnanswered 不得再用降级前的旧 results
// 计数把这些空 id 调用当成「已应答」留下。
func TestSanitizeDropsEmptyIDToolUseAfterDemotingItsResults(t *testing.T) {
	r := &Request{Messages: []Message{
		{Role: RoleUser, Content: []Block{{Type: BlockText, Text: "go"}}},
		{Role: RoleAssistant, Content: []Block{
			{Type: BlockToolUse, ToolUse: &ToolUse{ID: "", Name: "f1", Input: "{}"}},
			{Type: BlockToolUse, ToolUse: &ToolUse{ID: "", Name: "f2", Input: "{}"}},
		}},
		{Role: RoleUser, Content: []Block{
			{Type: BlockToolResult, ToolResult: &ToolResult{ToolUseID: "", Content: []Block{{Type: BlockText, Text: "r1"}}}},
			{Type: BlockToolResult, ToolResult: &ToolResult{ToolUseID: "", Content: []Block{{Type: BlockText, Text: "r2"}}}},
		}},
	}}
	notes := Sanitize(r)
	if len(notes) == 0 {
		t.Fatal("expected diagnostics for demoted results and dropped empty-id tool_use")
	}
	for mi, m := range r.Messages {
		for _, b := range m.Content {
			if b.Type == BlockToolUse {
				t.Fatalf("unanswered empty-id tool_use survived at msg %d: %+v", mi, b.ToolUse)
			}
			if b.Type == BlockToolResult {
				t.Fatalf("unanswered tool_result survived at msg %d: %+v", mi, b.ToolResult)
			}
		}
		if m.Role == RoleAssistant {
			t.Fatalf("emptied assistant message should have been dropped: %+v", m)
		}
	}
}

// 正常非空 id 的调用与结果不受空 id 邻居清理的影响。
func TestSanitizeKeepsHealthyPairBesideEmptyIDCalls(t *testing.T) {
	r := &Request{Messages: []Message{
		{Role: RoleAssistant, Content: []Block{
			{Type: BlockToolUse, ToolUse: &ToolUse{ID: "call_ok", Name: "ok", Input: "{}"}},
			{Type: BlockToolUse, ToolUse: &ToolUse{ID: "", Name: "bad", Input: "{}"}},
		}},
		{Role: RoleUser, Content: []Block{
			{Type: BlockToolResult, ToolResult: &ToolResult{ToolUseID: "call_ok", Content: []Block{{Type: BlockText, Text: "good"}}}},
			{Type: BlockToolResult, ToolResult: &ToolResult{ToolUseID: "", Content: []Block{{Type: BlockText, Text: "bad-res"}}}},
		}},
	}}
	Sanitize(r)
	var uses, results []string
	for _, m := range r.Messages {
		for _, b := range m.Content {
			if b.Type == BlockToolUse {
				uses = append(uses, b.ToolUse.ID)
			}
			if b.Type == BlockToolResult {
				results = append(results, b.ToolResult.ToolUseID)
			}
		}
	}
	if len(uses) != 1 || uses[0] != "call_ok" || len(results) != 1 || results[0] != "call_ok" {
		t.Fatalf("healthy pair disturbed: uses=%v results=%v", uses, results)
	}
}
