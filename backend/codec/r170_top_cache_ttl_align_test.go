package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r170EncodeAnthropic(t *testing.T, req *ir.Request) (map[string]any, []string) {
	t.Helper()
	oc, ok := codec.Outbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("anthropic outbound missing")
	}
	le := oc.(codec.LossyEncoder)
	body, notes, err := le.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	return m, notes
}

func r170LastMsgBlockCC(m map[string]any) map[string]any {
	msgs := m["messages"].([]any)
	lastMsg := msgs[len(msgs)-1].(map[string]any)
	content := lastMsg["content"].([]any)
	// 跳过 thinking 块找带缓存标记的文本块
	for i := len(content) - 1; i >= 0; i-- {
		cm := content[i].(map[string]any)
		if cc, ok := cm["cache_control"].(map[string]any); ok {
			return cc
		}
	}
	return nil
}

func TestTopCacheAlignsLastBlockDefaultTTLToTop1h(t *testing.T) {
	req := &ir.Request{
		Model:       "claude-sonnet-4-6",
		MaxTokens:   1024,
		TopCacheCtl: "ephemeral",
		TopCacheTTL: "1h",
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{
			{Type: ir.BlockText, Text: "hi", CacheCtl: "ephemeral"},
		}}},
	}
	m, notes := r170EncodeAnthropic(t, req)
	topCC, _ := m["cache_control"].(map[string]any)
	if topCC == nil || topCC["ttl"] != "1h" {
		t.Fatalf("top cache_control ttl must stay 1h: %v", topCC)
	}
	blockCC := r170LastMsgBlockCC(m)
	if blockCC == nil {
		t.Fatalf("last block cache_control must be kept, got nil")
	}
	if blockCC["ttl"] != "1h" {
		t.Errorf("block cache_control ttl = %v, want aligned 1h to avoid TTL-mismatch 400", blockCC["ttl"])
	}
	if !strings.Contains(strings.Join(notes, "\n"), "cache_control") {
		t.Errorf("expected cache_control TTL alignment note, got %v", notes)
	}
}

func TestTopCacheAlignsBlock1hToTopDefault5m(t *testing.T) {
	req := &ir.Request{
		Model:       "claude-sonnet-4-6",
		MaxTokens:   1024,
		TopCacheCtl: "ephemeral",
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{
			{Type: ir.BlockText, Text: "hi", CacheCtl: "ephemeral", CacheTTL: "1h"},
		}}},
	}
	m, _ := r170EncodeAnthropic(t, req)
	blockCC := r170LastMsgBlockCC(m)
	if blockCC == nil {
		t.Fatalf("block cache_control must be kept")
	}
	ttl, _ := blockCC["ttl"].(string)
	if ttl != "" && ttl != "5m" {
		t.Errorf("block cache_control ttl = %v, want default 5m aligned with top-level default", blockCC["ttl"])
	}
}

func TestTopCacheSameTTLUnchanged(t *testing.T) {
	req := &ir.Request{
		Model:       "claude-sonnet-4-6",
		MaxTokens:   1024,
		TopCacheCtl: "ephemeral",
		TopCacheTTL: "1h",
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{
			{Type: ir.BlockText, Text: "hi", CacheCtl: "ephemeral", CacheTTL: "1h"},
		}}},
	}
	m, notes := r170EncodeAnthropic(t, req)
	if cc := r170LastMsgBlockCC(m); cc == nil || cc["ttl"] != "1h" {
		t.Errorf("same TTL 1h must stay unchanged: %v", cc)
	}
	for _, n := range notes {
		if strings.Contains(n, "TTL") || strings.Contains(n, "ttl") {
			t.Errorf("unexpected TTL alignment note when TTLs already match: %s", n)
		}
	}
}

func TestTopCacheAlignsLastToolResultBlock(t *testing.T) {
	req := &ir.Request{
		Model:       "claude-sonnet-4-6",
		MaxTokens:   1024,
		TopCacheCtl: "ephemeral",
		TopCacheTTL: "1h",
		Messages: []ir.Message{
			{Role: ir.RoleAssistant, Content: []ir.Block{
				{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "toolu_1", Name: "get_weather"}},
			}},
			{Role: ir.RoleUser, Content: []ir.Block{
				{Type: ir.BlockToolResult, ToolResult: &ir.ToolResult{ToolUseID: "toolu_1"}, CacheCtl: "ephemeral", CacheTTL: "5m"},
			}},
		},
	}
	m, _ := r170EncodeAnthropic(t, req)
	msgs := m["messages"].([]any)
	lastContent := msgs[len(msgs)-1].(map[string]any)["content"].([]any)
	trCC := lastContent[0].(map[string]any)["cache_control"].(map[string]any)
	if trCC == nil || trCC["ttl"] != "1h" {
		t.Errorf("expected trailing tool_result cache_control ttl aligned to 1h, got %v", trCC)
	}
}
