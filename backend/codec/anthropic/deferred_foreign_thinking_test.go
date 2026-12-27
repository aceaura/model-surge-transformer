package anthropic

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func runAnthStreamEvents(t *testing.T, evs []ir.Event) ([]map[string]any, []string, []string) {
	t.Helper()
	enc := newStreamEncoder()
	var frames []string
	feed := func(list [][]byte) {
		for _, f := range list {
			frames = append(frames, string(f))
		}
	}
	for _, ev := range evs {
		out, err := enc.Encode(ev)
		if err != nil {
			t.Fatalf("Encode %v: %v", ev.Type, err)
		}
		feed(out)
	}
	feed(enc.Finish())

	var parsed []map[string]any
	for _, f := range frames {
		for _, line := range strings.Split(f, "\n") {
			if strings.HasPrefix(line, "data: ") {
				var m map[string]any
				if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &m); err != nil {
					t.Fatalf("bad SSE data %q: %v", line, err)
				}
				parsed = append(parsed, m)
			}
		}
	}
	return parsed, frames, enc.Notes()
}

func TestStreamDropsPureForeignThoughtSignatureShell(t *testing.T) {
	resp := &ir.Response{
		ID: "msg_1", Model: "gemini-3-pro", StopReason: ir.StopEndTurn,
		Content: []ir.Block{
			{Type: ir.BlockText, Text: "Hello world"},
			{Type: ir.BlockThinking, Thinking: &ir.Thinking{
				Text: "", Signature: "Z2VtaW5pLXJlYWwtdGhvdWdodC1zaWduYXR1cmU=", SignatureFrom: "gemini",
			}},
		},
	}
	parsed, frames, notes := runAnthStreamEvents(t, ir.ResponseEvents(resp))
	var startTypes []string
	for _, m := range parsed {
		if m["type"] == "content_block_start" {
			cb := m["content_block"].(map[string]any)
			startTypes = append(startTypes, cb["type"].(string))
		}
	}
	if strings.Join(startTypes, ",") != "text" {
		t.Errorf("expected only text content_block_start, got %v\nstream:\n%s", startTypes, strings.Join(frames, ""))
	}
	joinedNotes := strings.Join(notes, "\n")
	if !strings.Contains(joinedNotes, "dropped 1 empty thinking block(s)") {
		t.Errorf("missing empty thinking drop note in %v", notes)
	}
}

func TestStreamDeferredForeignThinkingStillDeliversText(t *testing.T) {
	resp := &ir.Response{
		ID: "msg_2", Model: "gemini-3-pro", StopReason: ir.StopEndTurn,
		Content: []ir.Block{
			{Type: ir.BlockThinking, Thinking: &ir.Thinking{
				Text: "let me think out loud", Signature: "c2ln", SignatureFrom: "gemini",
			}},
			{Type: ir.BlockText, Text: "done"},
		},
	}
	parsed, frames, _ := runAnthStreamEvents(t, ir.ResponseEvents(resp))
	thinkingStarts := 0
	var sb strings.Builder
	for _, m := range parsed {
		switch m["type"] {
		case "content_block_start":
			cb := m["content_block"].(map[string]any)
			if cb["type"] == "thinking" {
				thinkingStarts++
				if m["index"].(float64) != 0 {
					t.Errorf("thinking block client index = %v, want 0 (no holes)", m["index"])
				}
			}
		case "content_block_delta":
			d := m["delta"].(map[string]any)
			if d["type"] == "thinking_delta" {
				sb.WriteString(d["thinking"].(string))
			}
			if d["type"] == "signature_delta" {
				t.Errorf("foreign signature_delta must not be emitted: %v", d)
			}
		}
	}
	if thinkingStarts != 1 {
		t.Errorf("thinking content_block_start count = %d, want 1\nstream:\n%s", thinkingStarts, strings.Join(frames, ""))
	}
	if sb.String() != "let me think out loud" {
		t.Errorf("thinking_delta text = %q, want %q", sb.String(), "let me think out loud")
	}
}
