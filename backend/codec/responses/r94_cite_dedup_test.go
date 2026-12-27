package responses

import (
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func collectCitations(evs []ir.Event) []ir.Citation {
	var out []ir.Citation
	for _, ev := range evs {
		if ev.Type == ir.EvCitation {
			out = append(out, ev.Citations...)
		}
	}
	return out
}

// 官方 Responses 流的标准三帧序列（annotation.added → content_part.done →
// output_item.done）携带同一批标注时，实时 IR 流里每条引用只能出现一次；
// 否则直转目标 StreamEncoder 会让客户端把引用累加多份。
func TestStreamCitationsDedupAcrossAddedAndDoneFrames(t *testing.T) {
	ann2 := `{"type":"url_citation","url":"https://wx.test/2","title":"风",` +
		`"start_index":0,"end_index":2}`
	part := `{"type":"output_text","text":"` + citeFixture + `","annotations":[` + citeAnnotation + `,` + ann2 + `]}`
	item := `{"type":"message","id":"m1","status":"completed","role":"assistant","content":[` + part + `]}`
	frames := []string{
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"m1","role":"assistant"}}`,
		`{"type":"response.content_part.added","output_index":0,"content_index":0,"part":{"type":"output_text","text":""}}`,
		`{"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":"` + citeFixture + `"}`,
		`{"type":"response.output_text.annotation.added","output_index":0,"content_index":0,"annotation":` + citeAnnotation + `}`,
		`{"type":"response.content_part.done","output_index":0,"content_index":0,"part":` + part + `}`,
		`{"type":"response.output_item.done","output_index":0,"item":` + item + `}`,
		`{"type":"response.completed","response":{"id":"r1","status":"completed","output":[` + item + `]}}`,
	}
	got := collectCitations(feedRaw(t, frames...))
	if len(got) != 2 {
		t.Fatalf("want exactly 2 citation occurrences across full official sequence, got %d: %+v", len(got), got)
	}
	seen := map[string]int{}
	for _, c := range got {
		seen[c.URL]++
	}
	if seen["https://wx.test/1"] != 1 || seen["https://wx.test/2"] != 1 {
		t.Fatalf("citations not deduplicated per URL: %+v", got)
	}
}

// done 快照里的新引用仍须回补：annotation.added 给过 c1，content_part.done
// 带 [c1, c2] 时只补 c2；output_item.done 再带 [c1, c2] 则不再重发。
func TestStreamCitationsDoneBackfillsOnlyUnseen(t *testing.T) {
	ann2 := `{"type":"url_citation","url":"https://wx.test/2","title":"风",` +
		`"start_index":0,"end_index":2}`
	part := `{"type":"output_text","text":"` + citeFixture + `","annotations":[` + citeAnnotation + `,` + ann2 + `]}`
	item := `{"type":"message","id":"m1","status":"completed","role":"assistant","content":[` + part + `]}`
	got := collectCitations(feedRaw(t,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"m1","role":"assistant"}}`,
		`{"type":"response.content_part.added","output_index":0,"content_index":0,"part":{"type":"output_text","text":""}}`,
		`{"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":"`+citeFixture+`"}`,
		`{"type":"response.output_text.annotation.added","output_index":0,"content_index":0,"annotation":`+citeAnnotation+`}`,
		`{"type":"response.content_part.done","output_index":0,"content_index":0,"part":`+part+`}`,
		`{"type":"response.output_item.done","output_index":0,"item":`+item+`}`,
	))
	if len(got) != 2 || got[0].URL != "https://wx.test/1" || got[1].URL != "https://wx.test/2" {
		t.Fatalf("want [c1, c2] each once with c2 backfilled from done, got %+v", got)
	}
}

// 同一条 annotation.added 被上游重发时不重复下发；不同槽位的相同引用互不干扰。
func TestStreamCitationsDedupWithinSlotAndIndependentAcrossSlots(t *testing.T) {
	got := feedRaw(t,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"m1","role":"assistant","content":[]}}`,
		`{"type":"response.output_item.added","output_index":1,"item":{"type":"message","id":"m2","role":"assistant","content":[]}}`,
		`{"type":"response.content_part.added","output_index":0,"content_index":0,"part":{"type":"output_text","text":""}}`,
		`{"type":"response.content_part.added","output_index":1,"content_index":0,"part":{"type":"output_text","text":""}}`,
		`{"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":"`+citeFixture+`"}`,
		`{"type":"response.output_text.delta","output_index":1,"content_index":0,"delta":"`+citeFixture+`"}`,
		`{"type":"response.output_text.annotation.added","output_index":0,"content_index":0,"annotation":`+citeAnnotation+`}`,
		`{"type":"response.output_text.annotation.added","output_index":0,"content_index":0,"annotation":`+citeAnnotation+`}`,
		`{"type":"response.output_text.annotation.added","output_index":1,"content_index":0,"annotation":`+citeAnnotation+`}`,
	)
	if n := countType(got, ir.EvCitation); n != 2 {
		t.Fatalf("want 2 EvCitation events (1 per distinct slot), got %d: %+v", n, got)
	}
	for _, ev := range got {
		if ev.Type == ir.EvCitation && len(ev.Citations) != 1 {
			t.Fatalf("want 1 citation per event, got %+v", ev.Citations)
		}
	}
}
