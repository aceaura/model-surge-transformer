package responses

import (
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// output_item.done 缺 item 或 item:null 时，若该槽 reasoning 仍开着，
// itemDone 尾部不得解引用 nil 的 ev.Item；应照常闭块并完成整流收尾。
func TestStreamDecodeItemDoneNilItemClosesReasoningWithoutPanic(t *testing.T) {
	for _, tc := range []struct {
		name string
		ev   string
		data string
	}{
		{"sse header type without item", "response.output_item.done", `{"output_index":0}`},
		{"explicit null item", "response.output_item.done", `{"type":"response.output_item.done","output_index":0,"item":null}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newStreamDecoder()
			var agg ir.Aggregator
			feed := func(ev, data string) {
				t.Helper()
				evs, err := d.Feed(ev, data)
				if err != nil {
					t.Fatalf("Feed: %v", err)
				}
				for _, e := range evs {
					agg.Add(e)
				}
			}
			feed("", `{"type":"response.created","response":{"id":"r1","model":"m","status":"in_progress"}}`)
			feed("", `{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs1"}}`)
			feed(tc.ev, tc.data)
			feed("", `{"type":"response.completed","response":{"id":"r1","model":"m","status":"completed","output":[]}}`)
			for _, e := range d.Finish() {
				agg.Add(e)
			}
			resp := agg.Response()
			if resp.StopReason != ir.StopEndTurn {
				t.Fatalf("StopReason = %q, want end_turn", resp.StopReason)
			}
			thinking := 0
			for _, b := range resp.Content {
				if b.Type == ir.BlockThinking {
					thinking++
				}
			}
			if thinking != 1 {
				t.Fatalf("thinking blocks = %d, want 1 (closed once)", thinking)
			}
		})
	}
}
