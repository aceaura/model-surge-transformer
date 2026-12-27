package codec_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r85ToolResultReq(tr ir.Block, extras ...ir.Block) *ir.Request {
	return &ir.Request{
		Model:     "claude-sonnet-4-5",
		MaxTokens: 256,
		Messages: []ir.Message{
			{Role: ir.RoleAssistant, Content: []ir.Block{{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "t1", Name: "ping"}}}},
			{Role: ir.RoleUser, Content: append([]ir.Block{tr}, extras...)},
		},
	}
}

func r85Decode(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func r85ToolResultWire(m map[string]any) map[string]any {
	msgs := m["messages"].([]any)
	last := msgs[len(msgs)-1].(map[string]any)
	return last["content"].([]any)[0].(map[string]any)
}

func TestR85AnthropicToolResultNestedCacheHoisted(t *testing.T) {
	out, ok := codec.Outbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("no anthropic outbound")
	}
	req := r85ToolResultReq(ir.Block{
		Type: ir.BlockToolResult,
		ToolResult: &ir.ToolResult{ToolUseID: "t1", Content: []ir.Block{
			{Type: ir.BlockText, Text: "part1"},
			{Type: ir.BlockText, Text: "part2", CacheCtl: "ephemeral", CacheTTL: "1h"},
		}},
	})
	b, notes, err := out.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := out.EncodeRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(plain, b) {
		t.Fatalf("EncodeRequest and EncodeRequestLossy differ:\n%s\n%s", plain, b)
	}
	tr := r85ToolResultWire(r85Decode(t, b))
	cc, ok := tr["cache_control"].(map[string]any)
	if !ok || cc["type"] != "ephemeral" || cc["ttl"] != "1h" {
		t.Fatalf("outer cache_control not hoisted with ttl: %v (body=%s)", tr["cache_control"], b)
	}
	for _, part := range tr["content"].([]any) {
		if _, has := part.(map[string]any)["cache_control"]; has {
			t.Errorf("nested cache_control survived: %v", part)
		}
	}
	if !strings.Contains(strings.Join(notes, "\n"), "moved nested cache_control") {
		t.Errorf("expected move note, got %v", notes)
	}
	// 调用方原始 IR 未被改动。
	if got := req.Messages[1].Content[0].ToolResult.Content[1].CacheCtl; got != "ephemeral" {
		t.Errorf("caller IR mutated: nested CacheCtl=%q", got)
	}
}

func TestR85AnthropicToolResultMultipleNestedOneBreakpoint(t *testing.T) {
	out, _ := codec.Outbound(codec.ProtocolAnthropic)
	// 3 个 tool_result，每个内含 2 个嵌套断点：上提后是 3 个外层断点（<=4 上限），
	// 不应再触发 budgetCache 的 4 上限裁剪。
	var msgs []ir.Message
	msgs = append(msgs, ir.Message{Role: ir.RoleAssistant, Content: []ir.Block{
		{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "t1", Name: "a"}},
		{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "t2", Name: "b"}},
		{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "t3", Name: "c"}},
	}})
	var userContent []ir.Block
	for _, id := range []string{"t1", "t2", "t3"} {
		userContent = append(userContent, ir.Block{
			Type: ir.BlockToolResult,
			ToolResult: &ir.ToolResult{ToolUseID: id, Content: []ir.Block{
				{Type: ir.BlockText, Text: "x", CacheCtl: "ephemeral", CacheTTL: "5m"},
				{Type: ir.BlockText, Text: "y", CacheCtl: "ephemeral", CacheTTL: "1h"},
			}},
		})
	}
	msgs = append(msgs, ir.Message{Role: ir.RoleUser, Content: userContent})
	req := &ir.Request{Model: "claude-sonnet-4-5", MaxTokens: 256, Messages: msgs}

	b, _, err := out.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if got := strings.Count(s, `"cache_control"`); got != 3 {
		t.Fatalf("expected exactly 3 outer cache_control, got %d: %s", got, s)
	}
	if got := strings.Count(s, `"ttl":"1h"`); got != 3 {
		t.Errorf("last nested marker (1h) should win on each tool_result, got %d: %s", got, s)
	}
}

func TestR85AnthropicToolResultOuterOnlyUnchanged(t *testing.T) {
	out, _ := codec.Outbound(codec.ProtocolAnthropic)
	req := r85ToolResultReq(ir.Block{
		Type: ir.BlockToolResult, CacheCtl: "ephemeral", CacheTTL: "5m",
		ToolResult: &ir.ToolResult{ToolUseID: "t1", Content: []ir.Block{{Type: ir.BlockText, Text: "ok"}}},
	})
	b, notes, err := out.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatal(err)
	}
	tr := r85ToolResultWire(r85Decode(t, b))
	if cc, ok := tr["cache_control"].(map[string]any); !ok || cc["ttl"] != "5m" {
		t.Fatalf("outer cache_control lost: %v", tr["cache_control"])
	}
	if strings.Contains(strings.Join(notes, "\n"), "tool_result.cache_control") {
		t.Errorf("unexpected note when only outer marker exists: %v", notes)
	}
}
