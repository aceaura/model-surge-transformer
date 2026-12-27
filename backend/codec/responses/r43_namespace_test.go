package responses

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
)

func TestR43NamespaceContainerExpandsUniqueNames(t *testing.T) {
	raw := `{
		"model":"gpt-5",
		"input":"hi",
		"tools":[
			{"type":"namespace","name":"multi_agent","description":"agents","tools":[
				{"type":"function","name":"spawn_agent","description":"spawn","parameters":{"type":"object","properties":{"task":{"type":"string"}}},"strict":true},
				{"type":"function","name":"wait","parameters":{"type":"object"}},
				{"type":"web_search"}
			]},
			{"type":"function","name":"multi_agent__spawn_agent","description":"top-level collision"},
			{"type":"namespace","name":"mcp__fs__","tools":[
				{"type":"function","name":"read"},
				{"type":"function","name":"mcp__already"}
			]},
			{"type":"web_search","name":"ws_top"}
		]
	}`
	req, err := DecodeRequest([]byte(raw))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	var names []string
	for _, tool := range req.Tools {
		names = append(names, tool.Name)
	}
	want := []string{"multi_agent__spawn_agent__2", "multi_agent__wait", "multi_agent__spawn_agent", "mcp__fs__read", "mcp__already"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("tool names = %v, want %v", names, want)
	}
	if req.Tools[0].Description != "spawn" || req.Tools[0].Strict == nil || !*req.Tools[0].Strict {
		t.Fatalf("namespace member metadata not preserved: %+v", req.Tools[0])
	}

	notes := req.DecodeNotes
	joined := strings.Join(notes, "\n")
	if !strings.Contains(joined, `skipped tool "ws_top": unsupported type "web_search"`) {
		t.Fatalf("top-level non-function tool must still be skipped with note: %v", notes)
	}
	if !strings.Contains(joined, "in namespace") || !strings.Contains(joined, "rewrote Responses namespace tool container") {
		t.Fatalf("expected non-function member skip note and namespace rewrite note: %v", notes)
	}
	var rewroteOnly []string
	for _, n := range notes {
		if strings.HasPrefix(n, "rewrote ") {
			rewroteOnly = append(rewroteOnly, n)
		}
	}
	if len(rewroteOnly) == 0 || codec.HasLoss(codec.DiagnosticsFromNotes(rewroteOnly, Name, "anthropic", codec.StageDecodeRequest)) {
		t.Fatalf("namespace expansion rewrite note must be lossless: %v", rewroteOnly)
	}
}

func TestR43NamespaceNoSkippedNoteForContainerItselfAndBridgeToAnthropic(t *testing.T) {
	raw := `{
		"model":"gpt-5",
		"messages_fallback":null,
		"input":"run agents",
		"tools":[{"type":"namespace","name":"ns","tools":[{"type":"function","name":"run","parameters":{"type":"object"}}]}]
	}`
	req, err := DecodeRequest([]byte(raw))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	for _, n := range req.DecodeNotes {
		if strings.HasPrefix(n, "skipped ") {
			t.Fatalf("namespace container with only function tools must not emit skipped note: %v", req.DecodeNotes)
		}
	}
	if len(req.Tools) != 1 || req.Tools[0].Name != "ns__run" {
		t.Fatalf("expected ns__run tool, got %+v", req.Tools)
	}

	// 跨族编码到 Anthropic：工具名 ns__run 原样进入上游 tools 数组。
	ai, ok := codec.Outbound("anthropic")
	if !ok {
		t.Fatal("anthropic inbound codec not registered")
	}
	body, err := ai.EncodeRequest(req)
	if err != nil {
		t.Fatalf("encode anthropic: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("anthropic body json: %v", err)
	}
	tools, _ := m["tools"].([]any)
	if len(tools) != 1 {
		t.Fatalf("anthropic tools = %v", m["tools"])
	}
	tm, _ := tools[0].(map[string]any)
	if tm["name"] != "ns__run" {
		t.Fatalf("anthropic tool name = %v, want ns__run", tm["name"])
	}
}
