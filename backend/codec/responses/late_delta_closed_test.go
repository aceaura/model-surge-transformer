package responses

import (
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestLateDeltaAfterItemDoneDoesNotReopenBlock(t *testing.T) {
	feedAll := func(t *testing.T, frames [][2]string) []ir.Event {
		t.Helper()
		d := newStreamDecoder()
		var all []ir.Event
		for _, f := range frames {
			evs, err := d.Feed(f[0], f[1])
			if err != nil {
				t.Fatalf("Feed(%s) error: %v", f[0], err)
			}
			all = append(all, evs...)
		}
		all = append(all, d.Finish()...)
		return all
	}

	prefixMsg := [][2]string{
		{evCreated, `{"type":"response.created","response":{"id":"resp_1","object":"response","created_at":1,"model":"gpt-test","status":"in_progress","output":[]}}`},
		{evOutputItemAdded, `{"type":"response.output_item.added","output_index":0,"item":{"id":"msg_up_1","type":"message","status":"in_progress","role":"assistant","content":[]}}`},
		{evContentPartAdded, `{"type":"response.content_part.added","item_id":"msg_up_1","output_index":0,"content_index":0,"part":{"type":"output_text","text":"","annotations":[]}}`},
		{evOutputTextDelta, `{"type":"response.output_text.delta","item_id":"msg_up_1","output_index":0,"content_index":0,"delta":"Hello"}`},
		{evOutputTextDone, `{"type":"response.output_text.done","item_id":"msg_up_1","output_index":0,"content_index":0,"text":"Hello"}`},
		{evOutputItemDone, `{"type":"response.output_item.done","output_index":0,"item":{"id":"msg_up_1","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"Hello","annotations":[]}]}}`},
	}

	// 1. 同一 item_id 在 output_item.done 后迟到 delta / part.added 均不得重开块。
	lateSame := append(append([][2]string{}, prefixMsg...),
		[2]string{evOutputTextDelta, `{"type":"response.output_text.delta","item_id":"msg_up_1","output_index":0,"content_index":0,"delta":"Hello"}`},
		[2]string{evContentPartAdded, `{"type":"response.content_part.added","item_id":"msg_up_1","output_index":0,"content_index":0,"part":{"type":"output_text","text":"Hello"}}`},
		[2]string{evCompleted, `{"type":"response.completed","response":{"id":"resp_1","object":"response","created_at":1,"model":"gpt-test","status":"completed","output":[{"id":"msg_up_1","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"Hello","annotations":[]}]}]}}`},
	)
	evs := feedAll(t, lateSame)
	starts, text := 0, ""
	for _, e := range evs {
		if e.Type == ir.EvBlockStart {
			starts++
		}
		if e.Type == ir.EvTextDelta {
			text += e.Text
		}
	}
	if starts != 1 || text != "Hello" {
		t.Fatalf("same-item late delta reopened block: starts=%d text=%q", starts, text)
	}

	// 2. reasoning item done 后迟到 reasoning delta 不重开 thinking 块，也不报 merged summary 注记。
	rFrames := [][2]string{
		{evCreated, `{"type":"response.created","response":{"id":"r2","model":"m","output":[]}}`},
		{evOutputItemAdded, `{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs_1","summary":[]}}`},
		{evReasoningSummaryText, `{"type":"response.reasoning_summary_text.delta","item_id":"rs_1","output_index":0,"summary_index":0,"delta":"think1"}`},
		{evOutputItemDone, `{"type":"response.output_item.done","output_index":0,"item":{"id":"rs_1","type":"reasoning","status":"completed","summary":[{"type":"summary_text","text":"think1"}]}}`},
		{evReasoningSummaryText, `{"type":"response.reasoning_summary_text.delta","item_id":"rs_1","output_index":0,"summary_index":2,"delta":"think2"}`},
		{evReasoningTextDelta, `{"type":"response.reasoning_text.delta","item_id":"rs_1","output_index":0,"delta":"think3"}`},
		{evCompleted, `{"type":"response.completed","response":{"id":"r2","model":"m","status":"completed","output":[]}}`},
	}
	evsR := feedAll(t, rFrames)
	rStarts, think := 0, ""
	for _, e := range evsR {
		if e.Type == ir.EvBlockStart {
			rStarts++
		}
		if e.Type == ir.EvThinkingDelta {
			think += e.Text
		}
	}
	if rStarts != 1 || think != "think1" {
		t.Fatalf("late reasoning delta reopened block: starts=%d think=%q", rStarts, think)
	}

	// 3. 同一 output_index 但换了新 item_id 的新条目：仍允许开新块。
	diffItem := append(append([][2]string{}, prefixMsg...),
		[2]string{evOutputTextDelta, `{"type":"response.output_text.delta","item_id":"msg_new_2","output_index":0,"content_index":0,"delta":"World"}`},
		[2]string{evCompleted, `{"type":"response.completed","response":{"id":"resp_1","model":"gpt-test","status":"completed","output":[]}}`},
	)
	evsD := feedAll(t, diffItem)
	textD := ""
	for _, e := range evsD {
		if e.Type == ir.EvTextDelta {
			textD += "|" + e.Text
		}
	}
	if textD != "|Hello|World" {
		t.Fatalf("different item_id on reused output_index was wrongly suppressed: %q", textD)
	}
}
