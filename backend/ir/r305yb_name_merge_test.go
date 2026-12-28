package ir

import "testing"

// r305ybText 构造一条带可选 Name / AudioID 的纯文本消息。自包含 helper。
func r305ybText(role Role, name, audioID, text string) Message {
	return Message{
		Role:    role,
		Name:    name,
		AudioID: audioID,
		Content: []Block{{Type: BlockText, Text: text}},
	}
}

// 控制组：相邻同角色、都无 Name 的消息照旧合并。修复前后都应 PASS。
func TestR305YBNamelessAdjacentStillMerged(t *testing.T) {
	r := &Request{
		Model: "m",
		Messages: []Message{
			r305ybText(RoleUser, "", "", "first"),
			r305ybText(RoleUser, "", "", "second"),
		},
	}
	Sanitize(r)
	if len(r.Messages) != 1 {
		t.Fatalf("nameless adjacent user messages should merge to 1, got %d: %#v", len(r.Messages), r.Messages)
	}
}

// 控制组：相邻同角色且 Name 相同（同一发送者）仍合并，Name 保留。修复前后 PASS。
func TestR305YBSameNameAdjacentStillMerged(t *testing.T) {
	r := &Request{
		Model: "m",
		Messages: []Message{
			r305ybText(RoleUser, "alice", "", "hi"),
			r305ybText(RoleUser, "alice", "", "hello"),
		},
	}
	Sanitize(r)
	if len(r.Messages) != 1 {
		t.Fatalf("same-name adjacent user messages should merge to 1, got %d", len(r.Messages))
	}
	if r.Messages[0].Name != "alice" {
		t.Fatalf("merged message lost Name: %q", r.Messages[0].Name)
	}
}

// 控制组：带 AudioID 的相邻消息不合并（既有治理）。修复前后都应 PASS。
func TestR305YBAudioIDAdjacentStillNotMerged(t *testing.T) {
	r := &Request{
		Model: "m",
		Messages: []Message{
			r305ybText(RoleUser, "", "audio_01Aa", "first"),
			r305ybText(RoleUser, "", "audio_02Bb", "second"),
		},
	}
	Sanitize(r)
	if len(r.Messages) != 2 {
		t.Fatalf("AudioID-carrying adjacent messages must not merge, got %d", len(r.Messages))
	}
}

// 缺陷组：相邻两条 user 分属 alice / bob 两个实体（群聊/agent 编排）。
// 合并只拼 Content，bob 的 Name 会静默消失、bob 的话被挂到 alice 名下。
// 必须保留两条独立消息及各自 Name。修复前合并成 1 条 → 本断言 FAIL。
func TestR305YBDistinctNamesNotMerged(t *testing.T) {
	r := &Request{
		Model: "m",
		Messages: []Message{
			r305ybText(RoleUser, "alice", "", "order 10086"),
			r305ybText(RoleUser, "bob", "", "3 returns"),
		},
	}
	Sanitize(r)
	if len(r.Messages) != 2 {
		t.Fatalf("distinct-name adjacent user messages must stay separate, got %d: %#v", len(r.Messages), r.Messages)
	}
	if r.Messages[0].Name != "alice" || r.Messages[1].Name != "bob" {
		t.Fatalf("sender identities lost/altered: %q / %q", r.Messages[0].Name, r.Messages[1].Name)
	}
	if r.Messages[0].Content[0].Text != "order 10086" || r.Messages[1].Content[0].Text != "3 returns" {
		t.Fatalf("message texts misattributed: %#v", r.Messages)
	}
}

// 缺陷组：相邻两条 user，一条有名 alice、一条无名。Name 不同（"" != "alice"）
// 同样不该合并——无名那条被并进 alice 会凭空获得 alice 的身份。修复前合并 → FAIL。
func TestR305YBNameVsEmptyNotMerged(t *testing.T) {
	r := &Request{
		Model: "m",
		Messages: []Message{
			r305ybText(RoleUser, "alice", "", "hi"),
			r305ybText(RoleUser, "", "", "hello"),
		},
	}
	Sanitize(r)
	if len(r.Messages) != 2 {
		t.Fatalf("named vs nameless adjacent user messages must stay separate, got %d: %#v", len(r.Messages), r.Messages)
	}
	if r.Messages[0].Name != "alice" || r.Messages[1].Name != "" {
		t.Fatalf("sender identities altered: %q / %q", r.Messages[0].Name, r.Messages[1].Name)
	}
}
