package ir

// Placement: backend/ir/r320sc_toolcall_name_merge_test.go  package ir
//
// Lane C (trailing assistant message normalization): mergeAdjacentToolCallAssistants
// merges adjacent assistant turns that each carry BlockToolUse, guarding AudioID
// but NOT Name. The sibling mergeAdjacentRoles got the Name guard in bf8b979
// (locked by R305YB for pure-text user turns), but this tool-call merge path was
// missed. In group-chat / agent orchestration two adjacent assistant tool-call
// turns can belong to different senders (alice / bob); merging only concatenates
// Content, so bob's Name silently vanishes and bob's tool calls are attributed to
// alice. Fix: require last.Name == m.Name (same sender, incl. both empty) before
// merging, mirroring mergeAdjacentRoles; different names stay separate and the
// cross-family diagnostics report the one non-alternation.

import "testing"

// r320scToolUse builds a tool_use block with a realistic call id.
func r320scToolUse(id, name string) Block {
	return Block{Type: BlockToolUse, ToolUse: &ToolUse{ID: id, Name: name, Input: `{}`}}
}

// r320scToolResult builds a matching tool_result so the calls survive pairTools
// (unanswered tool_use would otherwise be dropped, confounding the merge probe).
func r320scToolResult(id string) Block {
	return Block{Type: BlockToolResult, ToolResult: &ToolResult{
		ToolUseID: id,
		Content:   []Block{{Type: BlockText, Text: "ok"}},
	}}
}

func r320scAssistants(r *Request) []Message {
	var out []Message
	for _, m := range r.Messages {
		if m.Role == RoleAssistant {
			out = append(out, m)
		}
	}
	return out
}

// 缺陷组：相邻两条 assistant 调用回合分属 alice / bob。修复前合并成一条、bob 的
// Name 与发起方身份静默消失 → 本断言 FAIL。
func TestR320SCDistinctNameToolCallAssistantsNotMerged(t *testing.T) {
	r := &Request{
		Model: "m",
		Messages: []Message{
			{Role: RoleAssistant, Name: "alice", Content: []Block{r320scToolUse("callWx9kLm2pQ7", "get_weather")}},
			{Role: RoleAssistant, Name: "bob", Content: []Block{r320scToolUse("callZt5nRv8sK3", "get_time")}},
			{Role: RoleUser, Content: []Block{r320scToolResult("callWx9kLm2pQ7"), r320scToolResult("callZt5nRv8sK3")}},
		},
	}
	Sanitize(r)
	as := r320scAssistants(r)
	if len(as) != 2 {
		t.Fatalf("distinct-name assistant tool-call turns must stay separate, got %d: %#v", len(as), as)
	}
	if as[0].Name != "alice" || as[1].Name != "bob" {
		t.Fatalf("sender identities lost/altered: %q / %q", as[0].Name, as[1].Name)
	}
	if as[0].Content[0].ToolUse.ID != "callWx9kLm2pQ7" || as[1].Content[0].ToolUse.ID != "callZt5nRv8sK3" {
		t.Fatalf("tool calls misattributed across senders: %#v", as)
	}
}

// 缺陷组变体：一条有名 alice、一条无名。Name 不同（"" != "alice"）同样不该合并，
// 否则无名那条凭空获得 alice 身份。修复前合并 → FAIL。
func TestR320SCNameVsEmptyToolCallAssistantsNotMerged(t *testing.T) {
	r := &Request{
		Model: "m",
		Messages: []Message{
			{Role: RoleAssistant, Name: "alice", Content: []Block{r320scToolUse("callWx9kLm2pQ7", "get_weather")}},
			{Role: RoleAssistant, Name: "", Content: []Block{r320scToolUse("callZt5nRv8sK3", "get_time")}},
			{Role: RoleUser, Content: []Block{r320scToolResult("callWx9kLm2pQ7"), r320scToolResult("callZt5nRv8sK3")}},
		},
	}
	Sanitize(r)
	as := r320scAssistants(r)
	if len(as) != 2 {
		t.Fatalf("named vs nameless assistant tool-call turns must stay separate, got %d: %#v", len(as), as)
	}
	if as[0].Name != "alice" || as[1].Name != "" {
		t.Fatalf("sender identities altered: %q / %q", as[0].Name, as[1].Name)
	}
}

// 控制组：相邻两条 assistant 调用回合同名 alice（同一发送者）仍合并，Name 保留。
// 修复前后都 PASS。
func TestR320SCSameNameToolCallAssistantsStillMerged(t *testing.T) {
	r := &Request{
		Model: "m",
		Messages: []Message{
			{Role: RoleAssistant, Name: "alice", Content: []Block{r320scToolUse("callWx9kLm2pQ7", "get_weather")}},
			{Role: RoleAssistant, Name: "alice", Content: []Block{r320scToolUse("callZt5nRv8sK3", "get_time")}},
			{Role: RoleUser, Content: []Block{r320scToolResult("callWx9kLm2pQ7"), r320scToolResult("callZt5nRv8sK3")}},
		},
	}
	Sanitize(r)
	as := r320scAssistants(r)
	if len(as) != 1 {
		t.Fatalf("same-name assistant tool-call turns should merge to 1, got %d: %#v", len(as), as)
	}
	if as[0].Name != "alice" {
		t.Fatalf("merged message lost Name: %q", as[0].Name)
	}
	if len(as[0].Content) != 2 {
		t.Fatalf("merged turn should carry both tool calls, got %d blocks", len(as[0].Content))
	}
}

// 控制组：相邻两条 assistant 调用回合都无名仍合并（既有治理）。修复前后都 PASS。
func TestR320SCNamelessToolCallAssistantsStillMerged(t *testing.T) {
	r := &Request{
		Model: "m",
		Messages: []Message{
			{Role: RoleAssistant, Content: []Block{r320scToolUse("callWx9kLm2pQ7", "get_weather")}},
			{Role: RoleAssistant, Content: []Block{r320scToolUse("callZt5nRv8sK3", "get_time")}},
			{Role: RoleUser, Content: []Block{r320scToolResult("callWx9kLm2pQ7"), r320scToolResult("callZt5nRv8sK3")}},
		},
	}
	Sanitize(r)
	as := r320scAssistants(r)
	if len(as) != 1 {
		t.Fatalf("nameless assistant tool-call turns should merge to 1, got %d: %#v", len(as), as)
	}
	if len(as[0].Content) != 2 {
		t.Fatalf("merged turn should carry both tool calls, got %d blocks", len(as[0].Content))
	}
}
