package responses

import (
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// 与工具 callOutputIndex 同机制：message/reasoning 也按 item_id 二级索引纠偏 output_index。
// 上游漂移或省略 output_index（默认 0）时，推理增量不能并进块 0 的文本，文本增量不能塞进推理块。
func TestResponsesTextReasoningRouteByItemIDOnOutputIndexDrift(t *testing.T) {
	d := newStreamDecoder()
	feed := func(ev, data string) []ir.Event {
		out, err := d.Feed(ev, data)
		if err != nil {
			t.Fatalf("Feed %s: %v", ev, err)
		}
		return out
	}
	feed(evCreated, `{"type":"response.created","response":{"id":"r1","model":"m","output":[]}}`)
	feed(evOutputItemAdded, `{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"msg_a","role":"assistant","content":[]}}`)
	starts := feed(evOutputItemAdded, `{"type":"response.output_item.added","output_index":1,"item":{"type":"reasoning","id":"rs_b","summary":[]}}`)
	var thinkIdx = -1
	for _, e := range starts {
		if e.Type == ir.EvBlockStart && e.Block != nil && e.Block.Type == ir.BlockThinking {
			thinkIdx = e.Index
		}
	}
	if thinkIdx < 0 {
		t.Fatalf("reasoning itemAdded did not start thinking block: %+v", starts)
	}

	// rs_b 的推理增量错带 output_index:0（或省略默认 0），item_id=rs_b 应路由回 thinkIdx。
	evs := feed(evReasoningSummaryText, `{"type":"response.reasoning_summary_text.delta","item_id":"rs_b","output_index":0,"summary_index":0,"delta":"think-s"}`)
	gotThink := false
	for _, e := range evs {
		if e.Type == ir.EvThinkingDelta {
			gotThink = true
			if e.Index != thinkIdx {
				t.Fatalf("thinking delta index = %d, want %d", e.Index, thinkIdx)
			}
		}
		if e.Type == ir.EvTextDelta {
			t.Fatalf("thinking delta leaked as text: %+v", e)
		}
	}
	if !gotThink {
		t.Fatalf("no thinking delta emitted: %+v", evs)
	}

	// msg_a 的文本增量错带 output_index:1，item_id=msg_a 应开/入 output_index=0 对应的文本槽而非 thinkIdx。
	partEv := feed(evContentPartAdded, `{"type":"response.content_part.added","item_id":"msg_a","output_index":1,"content_index":0,"part":{"type":"output_text","text":""}}`)
	var textIdx = -1
	for _, e := range partEv {
		if e.Type == ir.EvBlockStart {
			textIdx = e.Index
			if e.Index == thinkIdx {
				t.Fatal("text part merged into thinking block index")
			}
		}
	}
	txtEv := feed(evOutputTextDelta, `{"type":"response.output_text.delta","item_id":"msg_a","output_index":1,"content_index":0,"delta":"answer-t"}`)
	foundTxt := false
	for _, e := range txtEv {
		if e.Type == ir.EvTextDelta {
			foundTxt = true
			if textIdx >= 0 && e.Index != textIdx {
				t.Fatalf("text delta index = %d, want %d", e.Index, textIdx)
			}
			if e.Index == thinkIdx {
				t.Fatalf("text delta routed into thinking block %d", thinkIdx)
			}
		}
	}
	if !foundTxt {
		t.Fatalf("no text delta emitted: %+v", txtEv)
	}

	// item.done 的 output_index 漂移为 0（item.id=rs_b）：应闭 thinkIdx，而不是闭文本块。
	doneEvs := feed(evOutputItemDone, `{"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"rs_b","summary":[{"type":"summary_text","text":"think-s"}],"status":"completed"}}`)
	stoppedThink, stoppedText := false, false
	for _, e := range doneEvs {
		if e.Type == ir.EvBlockStop {
			if e.Index == thinkIdx {
				stoppedThink = true
			}
			if e.Index == textIdx && textIdx >= 0 {
				stoppedText = true
			}
		}
	}
	if !stoppedThink {
		t.Fatalf("done did not close thinking block %d: %+v", thinkIdx, doneEvs)
	}
	if stoppedText {
		t.Fatalf("done wrongly closed text block %d: %+v", textIdx, doneEvs)
	}
}
