package chatcompletions

import (
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestChatInterleavedReasoningTextAllocatesSequentialBlocks(t *testing.T) {
	dec := newStreamDecoder()
	var agg ir.Aggregator
	var all []ir.Event
	feed := func(raw string) {
		t.Helper()
		evs, err := dec.Feed("", raw)
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range evs {
			agg.Add(ev)
		}
		all = append(all, evs...)
	}
	feed(`{"id":"c1","model":"m","choices":[{"index":0,"delta":{"reasoning_content":"R1"}}]}`)
	feed(`{"id":"c1","model":"m","choices":[{"index":0,"delta":{"content":"T1"}}]}`)
	feed(`{"id":"c1","model":"m","choices":[{"index":0,"delta":{"reasoning_content":"R2"}}]}`)
	feed(`{"id":"c1","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
	for _, ev := range dec.Finish() {
		agg.Add(ev)
	}

	resp := agg.Response()
	if len(resp.Content) != 3 {
		t.Fatalf("expected 3 sequential IR blocks, got %d: %+v", len(resp.Content), resp.Content)
	}
	wantTypes := []ir.BlockType{ir.BlockThinking, ir.BlockText, ir.BlockThinking}
	wantText := []string{"R1", "T1", "R2"}
	for i, b := range resp.Content {
		if b.Type != wantTypes[i] {
			t.Fatalf("block %d type = %v, want %v", i, b.Type, wantTypes[i])
		}
		got := b.Text
		if b.Thinking != nil {
			got = b.Thinking.Text
		}
		if got != wantText[i] {
			t.Fatalf("block %d text = %q, want %q", i, got, wantText[i])
		}
	}

	// 块事件必须严格顺序：start -> deltas -> stop -> 下一个 start（索引两两不同）。
	open := -1
	for _, ev := range all {
		switch ev.Type {
		case ir.EvBlockStart:
			if open != -1 {
				t.Fatalf("block %d started while block %d still open", ev.Index, open)
			}
			open = ev.Index
		case ir.EvBlockStop:
			if ev.Index != open {
				t.Fatalf("stop index %d does not match open block %d", ev.Index, open)
			}
			open = -1
		case ir.EvThinkingDelta, ir.EvTextDelta:
			if ev.Index != open {
				t.Fatalf("delta index %d on non-open block (open=%d)", ev.Index, open)
			}
		}
	}
	if open != -1 {
		t.Fatalf("block %d left open at end of stream", open)
	}
}
