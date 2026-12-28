// Placement: backend/ir/r338lc_dedupe_cited_test.go
// package ir
package ir

import "testing"

// r338lc 钉住 DedupeCitations / 聚合器对「同 URL、不同被引原文、无范围」引用的
// 保全。gemini groundingSupports 与 chat url_citation 都会下发同一来源支撑正文
// 多个不同片段的多条引用（Start/End 全零、无 Raw）；去重键若漏掉 CitedText，
// 聚合器累块时会把后几段当成首段的重复吞掉，非流式客户端比上游少了几处出处。

// r338lcSeg 构造一条无范围、无 Raw 的 URL 引用，只以 CitedText 区分片段。
func r338lcSeg(url, cited string) Citation {
	return Citation{URL: url, Title: "Shared Source", CitedText: cited}
}

// 缺陷组：同 URL 的两段不同被引原文必须各保留一条。
// pre-fix 键为 (Raw,URL,Start,End)，两条全零范围同 URL → 折叠成 1，断言 FAIL。
func TestR338LCDedupeKeepsSameURLDifferentCitedText(t *testing.T) {
	in := []Citation{
		r338lcSeg("https://example.com/shared", "Alpha segment"),
		r338lcSeg("https://example.com/shared", "Beta second"),
	}
	got := DedupeCitations(in)
	if len(got) != 2 {
		t.Fatalf("same URL different cited_text must keep 2, got %d: %+v", len(got), got)
	}
	if got[0].CitedText != "Alpha segment" || got[1].CitedText != "Beta second" {
		t.Errorf("segment order/content lost: %+v", got)
	}
}

// 对照组：真正的重复（URL+CitedText+范围全同）仍去重成一条。pre/post 均 PASS。
func TestR338LCDedupeStillCollapsesTrueDuplicates(t *testing.T) {
	c := Citation{URL: "https://example.com/shared", CitedText: "Alpha segment", Start: 0, End: 13}
	got := DedupeCitations([]Citation{c, c})
	if len(got) != 1 {
		t.Fatalf("true duplicate must collapse to 1, got %d: %+v", len(got), got)
	}
	// 同 URL 同被引原文但范围不同仍是两条（范围入键既有语义不变）。
	got2 := DedupeCitations([]Citation{
		{URL: "https://example.com/shared", CitedText: "x", Start: 0, End: 1},
		{URL: "https://example.com/shared", CitedText: "x", Start: 2, End: 3},
	})
	if len(got2) != 2 {
		t.Fatalf("different range must keep 2, got %d: %+v", len(got2), got2)
	}
}

// 端到端缺陷组：gemini 流式多段同 URL 引用经聚合器落到同一文本块后必须保全 3 条。
// 复刻 r231 流式夹具的引用批（shared×2 段 + other×1 段），无 partIndex → 同块。
// pre-fix 聚合器 DedupeCitations 折叠 shared 的两段 → 只剩 2，断言 FAIL。
func TestR338LCAggregatorPreservesMultiSegmentSameURL(t *testing.T) {
	a := &Aggregator{}
	a.Add(Event{Type: EvBlockStart, Index: 0, Block: &Block{Type: BlockText}})
	a.Add(Event{Type: EvTextDelta, Index: 0, Text: "Alpha segment here. Beta second part."})
	a.Add(Event{Type: EvCitation, Index: 0, Citations: []Citation{
		r338lcSeg("https://example.com/shared", "Alpha segment"),
		r338lcSeg("https://example.com/shared", "Beta second"),
		{URL: "https://example.com/other", Title: "Other Source", CitedText: "Beta second"},
	}})
	a.Add(Event{Type: EvBlockStop, Index: 0})

	resp := a.Response()
	if len(resp.Content) != 1 {
		t.Fatalf("citation must not open a new block: %#v", resp.Content)
	}
	cs := resp.Content[0].Citations
	if len(cs) != 3 {
		t.Fatalf("aggregated multi-segment citations = %d, want 3: %+v", len(cs), cs)
	}
	byURLCited := map[string]int{}
	for _, c := range cs {
		byURLCited[c.URL+"|"+c.CitedText]++
	}
	for _, want := range []string{
		"https://example.com/shared|Alpha segment",
		"https://example.com/shared|Beta second",
		"https://example.com/other|Beta second",
	} {
		if byURLCited[want] != 1 {
			t.Errorf("missing/duplicated segment %q: %+v", want, byURLCited)
		}
	}
}

// 端到端对照组：跨帧重复携带的同一 (URL,CitedText) 引用仍去重成一条。pre/post 均 PASS。
func TestR338LCAggregatorStillDedupesRepeatedFrame(t *testing.T) {
	a := &Aggregator{}
	a.Add(Event{Type: EvBlockStart, Index: 0, Block: &Block{Type: BlockText}})
	a.Add(Event{Type: EvTextDelta, Index: 0, Text: "Alpha segment here."})
	seg := r338lcSeg("https://example.com/shared", "Alpha segment")
	a.Add(Event{Type: EvCitation, Index: 0, Citations: []Citation{seg}})
	a.Add(Event{Type: EvCitation, Index: 0, Citations: []Citation{seg}})
	a.Add(Event{Type: EvBlockStop, Index: 0})

	cs := a.Response().Content[0].Citations
	if len(cs) != 1 {
		t.Fatalf("repeated identical citation must dedupe to 1, got %d: %+v", len(cs), cs)
	}
}
