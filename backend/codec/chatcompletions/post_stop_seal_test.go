package chatcompletions

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestStreamEncoderDropsEventsAfterEvMessageStop(t *testing.T) {
	e := newStreamEncoder()
	feed := func(ev ir.Event) [][]byte {
		t.Helper()
		out, err := e.Encode(ev)
		if err != nil {
			t.Fatalf("Encode(%v): %v", ev.Type, err)
		}
		return out
	}
	feed(ir.Event{Type: ir.EvMessageStart, MessageID: "chatcmpl-1", Model: "gpt"})
	feed(ir.Event{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockText}})
	feed(ir.Event{Type: ir.EvTextDelta, Index: 0, Text: "hi"})
	end := feed(ir.Event{Type: ir.EvMessageStop, StopReason: ir.StopEndTurn})
	joined := ""
	for _, b := range end {
		joined += string(b)
	}
	if !strings.Contains(joined, "[DONE]") {
		t.Fatalf("expected [DONE] on message stop, got %q", joined)
	}
	for _, ev := range []ir.Event{
		{Type: ir.EvTextDelta, Index: 0, Text: "LATE"},
		{Type: ir.EvBlockStart, Index: 1, Block: &ir.Block{Type: ir.BlockText}},
		{Type: ir.EvMessageStart, MessageID: "chatcmpl-2", Model: "gpt"},
		{Type: ir.EvMessageStop, StopReason: ir.StopEndTurn},
	} {
		if out := feed(ev); len(out) != 0 {
			t.Fatalf("post-stop Encode(%v) must emit 0 frames, got %d", ev.Type, len(out))
		}
	}
}
