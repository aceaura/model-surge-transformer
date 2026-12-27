package responses

import (
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestStreamDecodeDropsEventsAfterCompleted(t *testing.T) {
	d := newStreamDecoder()
	feed := func(data string) []ir.Event {
		t.Helper()
		evs, err := d.Feed("", data)
		if err != nil {
			t.Fatalf("Feed(%s): %v", data, err)
		}
		return evs
	}
	var agg ir.Aggregator
	for _, ev := range feed(`{"type":"response.created","response":{"id":"r1","model":"gpt","status":"in_progress"}}`) {
		agg.Add(ev)
	}
	for _, ev := range feed(`{"type":"response.output_text.delta","output_index":0,"content_index":0,"item_id":"m1","delta":"first"}`) {
		agg.Add(ev)
	}
	for _, ev := range feed(`{"type":"response.completed","response":{"id":"r1","model":"gpt","status":"completed","output":[{"type":"message","id":"m1","role":"assistant","content":[{"type":"output_text","text":"first"}]}]}}`) {
		agg.Add(ev)
	}
	late := []string{
		`{"type":"response.output_text.delta","output_index":1,"content_index":0,"item_id":"m2","delta":"LATE"}`,
		`{"type":"response.output_item.added","output_index":2,"item":{"type":"function_call","id":"fc_l","call_id":"call_l","name":"late_fn","arguments":""}}`,
		`{"type":"response.failed","response":{"id":"r1","status":"failed","error":{"code":"server_error","message":"late fail"}}}`,
	}
	for _, l := range late {
		if evs := feed(l); len(evs) != 0 {
			t.Fatalf("post-completed frame must emit no events, got %+v for %s", evs, l)
		}
	}
	for _, ev := range d.Finish() {
		agg.Add(ev)
	}
	resp := agg.Response()
	if resp.StopReason != ir.StopEndTurn {
		t.Fatalf("stop reason must remain end_turn, got %v", resp.StopReason)
	}
	var text string
	for _, b := range resp.Content {
		if b.Type == ir.BlockText {
			text += b.Text
		}
		if b.Type == ir.BlockToolUse {
			t.Fatalf("late tool block must not appear: %+v", b)
		}
	}
	if text != "first" {
		t.Fatalf("text must be 'first', got %q", text)
	}
}

func TestStreamDecodeDropsEventsAfterFailed(t *testing.T) {
	d := newStreamDecoder()
	if _, err := d.Feed("", `{"type":"response.failed","response":{"id":"r1","status":"failed","error":{"code":"server_error","message":"boom"}}}`); err != nil {
		t.Fatalf("failed feed: %v", err)
	}
	evs, err := d.Feed("", `{"type":"response.output_text.delta","output_index":0,"content_index":0,"item_id":"m2","delta":"LATE"}`)
	if err != nil {
		t.Fatalf("late feed err: %v", err)
	}
	if len(evs) != 0 {
		t.Fatalf("post-failed delta must emit no events, got %+v", evs)
	}
}
