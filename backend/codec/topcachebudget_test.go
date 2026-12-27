package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func cacheBlocks(texts ...string) []ir.Block {
	out := make([]ir.Block, 0, len(texts))
	for _, s := range texts {
		out = append(out, ir.Block{Type: ir.BlockText, Text: s, CacheCtl: "ephemeral"})
	}
	return out
}

func TestTopCacheCtlOccupiesBreakpointSlot(t *testing.T) {
	oc, _ := codec.Outbound(codec.ProtocolAnthropic)
	req := &ir.Request{
		Model:       "claude-sonnet-4-6",
		MaxTokens:   1024,
		TopCacheCtl: "ephemeral",
		System:      cacheBlocks("s1", "s2"),
		Messages: []ir.Message{
			{Role: ir.RoleUser, Content: cacheBlocks("u1", "u2")},
		},
	}
	notes := codec.ShapeRequest(req, codec.ProtocolAnthropic, oc.Caps())
	body, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("EncodeRequest: %v", err)
	}
	s := string(body)
	if n := strings.Count(s, `"cache_control":`); n != 4 {
		t.Errorf("total cache_control breakpoints = %d, want 4 (top + 3 blocks): %s", n, s)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	if m["cache_control"] == nil {
		t.Errorf("top-level cache_control lost: %s", s)
	}
	sys, _ := m["system"].([]any)
	if sys0, _ := sys[0].(map[string]any); sys0["cache_control"] != nil {
		t.Errorf("earliest block s1 should have been trimmed, still has cache_control: %v", sys0)
	}
	if sys1, _ := sys[1].(map[string]any); sys1["cache_control"] == nil {
		t.Errorf("later block s2 should keep cache_control: %v", sys1)
	}
	if !strings.Contains(strings.Join(notes, "; "), "at most 4 cache breakpoints") {
		t.Errorf("expected trim note containing budget limit, got %v", notes)
	}
}

func TestTopCacheCtlWithExcessBlocksStaysWithinFour(t *testing.T) {
	oc, _ := codec.Outbound(codec.ProtocolAnthropic)
	req := &ir.Request{
		Model:       "claude-sonnet-4-6",
		MaxTokens:   1024,
		TopCacheCtl: "ephemeral",
		TopCacheTTL: "1h",
		System:      cacheBlocks("s1", "s2", "s3"),
		Messages: []ir.Message{
			{Role: ir.RoleUser, Content: cacheBlocks("u1", "u2")},
		},
	}
	codec.ShapeRequest(req, codec.ProtocolAnthropic, oc.Caps())
	body, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("EncodeRequest: %v", err)
	}
	s := string(body)
	if n := strings.Count(s, `"cache_control":`); n != 4 {
		t.Errorf("5 blocks + top cache_control total = %d, want 4: %s", n, s)
	}
	if !strings.Contains(s, `"ttl":"1h"`) {
		t.Errorf("top-level ttl lost: %s", s)
	}
	if req.System[0].CacheCtl != "" || req.System[1].CacheCtl != "" {
		t.Errorf("earliest two system marks should be cleared, got %q %q", req.System[0].CacheCtl, req.System[1].CacheCtl)
	}
	if req.System[2].CacheCtl == "" || req.Messages[0].Content[0].CacheCtl == "" || req.Messages[0].Content[1].CacheCtl == "" {
		t.Error("last three block marks should survive")
	}
}

func TestTopCacheCtlWithinBudgetKeepsZeroTrimNotes(t *testing.T) {
	oc, _ := codec.Outbound(codec.ProtocolAnthropic)
	req := &ir.Request{
		Model:       "claude-sonnet-4-6",
		MaxTokens:   1024,
		TopCacheCtl: "ephemeral",
		System:      cacheBlocks("s1", "s2"),
		Messages: []ir.Message{
			{Role: ir.RoleUser, Content: cacheBlocks("u1")},
		},
	}
	notes := codec.ShapeRequest(req, codec.ProtocolAnthropic, oc.Caps())
	if strings.Contains(strings.Join(notes, "; "), "at most 4 cache breakpoints") {
		t.Errorf("1 top + 3 blocks (=4) must not trim or report budget note: %v", notes)
	}
	body, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(body), `"cache_control":`); n != 4 {
		t.Errorf("expected 4 breakpoints, got %d: %s", n, body)
	}
}
