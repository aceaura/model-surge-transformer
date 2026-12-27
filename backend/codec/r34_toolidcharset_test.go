package codec_test

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR34AnthropicToolIDCharsetShape(t *testing.T) {
	origIDs := []string{"mcp.fs.read:v1.2", "a.b", "a:b", "call_x__thought__ABC+def==", "ok_id-1"}
	req := &ir.Request{Model: "claude-1"}
	var asst, user []ir.Block
	for i, id := range origIDs {
		asst = append(asst, ir.Block{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{
			ID: id, Name: "grep", Input: "{}"}})
		user = append(user, ir.Block{Type: ir.BlockToolResult, ToolResult: &ir.ToolResult{
			ToolUseID: id, Content: []ir.Block{{Type: ir.BlockText, Text: "marker-" + string(rune('A'+i))}},
		}})
	}
	req.Messages = []ir.Message{
		{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "go"}}},
		{Role: ir.RoleAssistant, Content: asst},
		{Role: ir.RoleUser, Content: user},
	}

	oc, _ := codec.Outbound("anthropic")
	body, notes, err := oc.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
	var wire struct {
		Messages []struct {
			Role    string `json:"role"`
			Content []struct {
				Type      string `json:"type"`
				ID        string `json:"id"`
				ToolUseID string `json:"tool_use_id"`
				Content   []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		t.Fatal(err)
	}
	useByID := map[string]string{}
	var seenOrder []string
	resByMarker := map[string]string{}
	for _, m := range wire.Messages {
		for _, b := range m.Content {
			switch b.Type {
			case "tool_use":
				if !re.MatchString(b.ID) {
					t.Errorf("tool_use.id %q 不符合 ^[a-zA-Z0-9_-]+$", b.ID)
				}
				if _, dup := useByID[b.ID]; dup {
					t.Errorf("清洗后 tool_use.id 撞号: %q", b.ID)
				}
				seenOrder = append(seenOrder, b.ID)
				useByID[b.ID] = b.ID
			case "tool_result":
				if !re.MatchString(b.ToolUseID) {
					t.Errorf("tool_result.tool_use_id %q 不符合白名单", b.ToolUseID)
				}
				if len(b.Content) > 0 {
					resByMarker[b.Content[0].Text] = b.ToolUseID
				}
			}
		}
	}
	if len(seenOrder) != len(origIDs) {
		t.Fatalf("tool_use 数量 = %d, want %d (body=%s)", len(seenOrder), len(origIDs), body)
	}
	// 第 5 个原本合法的不动；第 4 个剥 __thought__ 后就是合法名。
	if seenOrder[4] != "ok_id-1" || seenOrder[3] != "call_x" {
		t.Errorf("合法/剥签名 id = %q, %q, want ok_id-1, call_x", seenOrder[4], seenOrder[3])
	}
	// 撞号候选 a.b 与 a:b 清洗后仍须各自配对到各自的 marker。
	for i := range origIDs {
		wantRes := "marker-" + string(rune('A'+i))
		if got := resByMarker[wantRes]; got != seenOrder[i] {
			t.Errorf("%s 的 tool_result 指向 %q, want %q", wantRes, got, seenOrder[i])
		}
	}
	foundRewrite := false
	for _, n := range notes {
		if strings.HasPrefix(n, "rewrote tool call id") {
			foundRewrite = true
		}
	}
	if !foundRewrite {
		t.Errorf("缺少 rewrote tool call id 无损注记: %v", notes)
	}
	// 原请求不被原地修改（调用方还要换目标重试）。
	if req.Messages[1].Content[0].ToolUse.ID != "mcp.fs.read:v1.2" {
		t.Errorf("调用方原请求被改了: %q", req.Messages[1].Content[0].ToolUse.ID)
	}

	// Chat 出站不受 Anthropic 白名单限制。
	ocChat, _ := codec.Outbound("chat_completions")
	cb, err := ocChat.EncodeRequest(req)
	if err != nil || !strings.Contains(string(cb), `"id":"mcp.fs.read:v1.2"`) {
		t.Errorf("chat 出站工具 id 不应被改写: err=%v body=%s", err, cb)
	}
}
