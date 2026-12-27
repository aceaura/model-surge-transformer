package codec

import (
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestToolNameRewritesForwardReverseAndNoFalsePositive(t *testing.T) {
	req := &ir.Request{
		Tools: []ir.Tool{
			{Name: "foo_bar"},
			{Name: "foo/bar"},
			{Name: "mcp.weather:get"},
			{Name: "clean_name"},
		},
	}
	caps := Capabilities{ToolNameCharsetRestricted: true}
	fwd, rev := ToolNameRewrites(req, caps)
	if len(fwd) != 2 {
		t.Fatalf("forward = %v, want 2 renamed entries", fwd)
	}
	wireSlash := fwd["foo/bar"]
	if wireSlash == "" || wireSlash == "foo_bar" {
		t.Fatalf("foo/bar wire name must not steal valid foo_bar: %v", wireSlash)
	}
	if rev["foo_bar"] != "" {
		t.Fatalf("legit foo_bar must never be in reverse table: %v", rev)
	}
	if rev[wireSlash] != "foo/bar" || rev[fwd["mcp.weather:get"]] != "mcp.weather:get" {
		t.Fatalf("reverse table wrong: %v", rev)
	}

	// 与 shapeToolNameCharset 实际整形结果一致。
	cloned := req.Clone()
	shapeToolNameCharset(cloned, caps, &noteCollector{name: "anthropic", seen: map[string]bool{}})
	gotNames := map[string]bool{}
	for _, tl := range cloned.Tools {
		gotNames[tl.Name] = true
	}
	for orig, wireName := range fwd {
		if !gotNames[wireName] {
			t.Fatalf("shapeToolNameCharset did not use predicted wire name %s (from %s)", wireName, orig)
		}
	}

	// 未改名请求返回空表。
	if f2, r2 := ToolNameRewrites(&ir.Request{Tools: []ir.Tool{{Name: "ok_name"}}}, caps); len(f2) != 0 || len(r2) != 0 {
		t.Fatalf("clean request must produce empty maps: %v %v", f2, r2)
	}
	// 无能力位不清洗。
	if f3, _ := ToolNameRewrites(req, Capabilities{}); len(f3) != 0 {
		t.Fatalf("caps without restriction must not rewrite: %v", f3)
	}

	// 事件与响应还原。
	evs := []ir.Event{
		{Type: ir.EvBlockStart, Block: &ir.Block{ToolUse: &ir.ToolUse{Name: wireSlash}}},
		{Type: ir.EvBlockStart, Block: &ir.Block{ToolUse: &ir.ToolUse{Name: "foo_bar"}}},
	}
	if n := RestoreToolNamesInEvents(evs, rev); n != 1 {
		t.Fatalf("restored events = %d, want 1", n)
	}
	if evs[0].Block.ToolUse.Name != "foo/bar" || evs[1].Block.ToolUse.Name != "foo_bar" {
		t.Fatalf("event names = %q, %q", evs[0].Block.ToolUse.Name, evs[1].Block.ToolUse.Name)
	}

	resp := &ir.Response{Content: []ir.Block{
		{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{Name: fwd["mcp.weather:get"]}},
		{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{Name: "foo_bar"}},
	}}
	if n := RestoreToolNamesInResponse(resp, rev); n != 1 {
		t.Fatalf("restored response = %d, want 1", n)
	}
	if resp.Content[0].ToolUse.Name != "mcp.weather:get" || resp.Content[1].ToolUse.Name != "foo_bar" {
		t.Fatalf("response names = %q, %q", resp.Content[0].ToolUse.Name, resp.Content[1].ToolUse.Name)
	}
}
