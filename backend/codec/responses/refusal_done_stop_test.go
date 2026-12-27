package responses

import (
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// refusal 经 done-only / part.done / item.done / 仅 SSE 头给类型的 refusal.delta
// 到达时，都须产出 BlockRefusal 并把停因标成 content_filter（上游未给 output
// 快照时也不能退回 end_turn）。
func TestStreamDecodeRefusalPathsMarkContentFilter(t *testing.T) {
	cases := []struct {
		name  string
		event string
		frames [][2]string
	}{
		{"refusal.done only", "", [][2]string{
			{"response.refusal.done", `{"type":"response.refusal.done","output_index":0,"content_index":0,"refusal":"I cannot do that."}`},
		}},
		{"content_part.done refusal", "", [][2]string{
			{"response.content_part.done", `{"type":"response.content_part.done","output_index":0,"content_index":0,"part":{"type":"refusal","refusal":"I cannot do that."}}`},
		}},
		{"item.done refusal part", "", [][2]string{
			{"response.output_item.done", `{"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"m1","role":"assistant","content":[{"type":"refusal","refusal":"I cannot do that."}]}}`},
		}},
		{"header-only refusal.delta", "", [][2]string{
			{"response.refusal.delta", `{"output_index":0,"content_index":0,"delta":"I cannot do that."}`},
		}},
	}
	for _, tc := range cases {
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
			for _, f := range tc.frames {
				feed(f[0], f[1])
			}
			feed("", `{"type":"response.completed","response":{"id":"r1","model":"m","status":"completed"}}`)
			for _, e := range d.Finish() {
				agg.Add(e)
			}
			resp := agg.Response()
			var refusalText string
			for _, b := range resp.Content {
				if b.Type == ir.BlockRefusal {
					refusalText += b.Text
				}
			}
			if refusalText != "I cannot do that." {
				t.Errorf("BlockRefusal text = %q, want 'I cannot do that.' (content=%+v)", refusalText, resp.Content)
			}
			if resp.StopReason != ir.StopContentFilter {
				t.Errorf("StopReason = %q, want content_filter", resp.StopReason)
			}
		})
	}
}
