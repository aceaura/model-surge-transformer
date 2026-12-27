package codec_test

import (
	"encoding/json"
	"testing"
	"unicode/utf8"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

type r227wChatAnn struct {
	Type        string `json:"type"`
	URLCitation struct {
		URL        string `json:"url"`
		Title      string `json:"title"`
		StartIndex int    `json:"start_index"`
		EndIndex   int    `json:"end_index"`
		CitedText  string `json:"cited_text"`
	} `json:"url_citation"`
}

func r227wGeminiMultiGroundingBody(includePartIndex bool) []byte {
	pi0, pi2 := `"partIndex":0,`, `"partIndex":2,`
	if !includePartIndex {
		pi0, pi2 = "", ""
	}
	return []byte(`{"candidates":[{"index":0,"content":{"role":"model","parts":[` +
		`{"text":"Alpha segment here. "},` +
		`{"thought":true,"text":"inner thought"},` +
		`{"text":"Beta second part."}` +
		`]},"finishReason":"STOP","groundingMetadata":{` +
		`"groundingChunks":[` +
		`{"web":{"uri":"https://example.com/shared","title":"Shared Source"}},` +
		`{"web":{"uri":"https://example.com/other","title":"Other Source"}},` +
		`{"web":{"uri":"https://example.com/unref","title":"Unreferenced"}}],` +
		`"groundingSupports":[` +
		`{"segment":{` + pi0 + `"text":"Alpha segment","startIndex":0,"endIndex":13},"groundingChunkIndices":[0]},` +
		`{"segment":{` + pi2 + `"text":"Beta second","startIndex":0,"endIndex":10},"groundingChunkIndices":[0,1]}` +
		`]}}],"usageMetadata":{"promptTokenCount":9,"candidatesTokenCount":12}}`)
}

func r227wCountCitations(cs []ir.Citation) (map[string]int, map[string]int) {
	byURL := map[string]int{}
	byURLCited := map[string]int{}
	for _, c := range cs {
		byURL[c.URL]++
		byURLCited[c.URL+"|"+c.CitedText]++
	}
	return byURL, byURLCited
}

// 非流式：同一 URL 支撑多段不同正文 + 单段多来源时按 (support, chunkIdx) 展开，
// 并按官方 segment.partIndex 挂到对应 Part 的文本块（而非全堆到第一个文本块）。
func TestR227WGeminiMultiSegmentAndMultiSourceNonStreaming(t *testing.T) {
	oc, ok := codec.Outbound(codec.ProtocolGemini)
	if !ok {
		t.Fatal("gemini outbound missing")
	}
	ld, ok := oc.(codec.LossyResponseDecoder)
	if !ok {
		t.Fatal("gemini does not implement LossyResponseDecoder")
	}
	resp, _, err := ld.DecodeResponseLossy(r227wGeminiMultiGroundingBody(true))
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	var textIdx []int
	for i, b := range resp.Content {
		if b.Type == ir.BlockText {
			textIdx = append(textIdx, i)
		}
	}
	if len(textIdx) != 2 {
		t.Fatalf("expected 2 IR text blocks, got %d", len(textIdx))
	}
	b0 := resp.Content[textIdx[0]]
	b1 := resp.Content[textIdx[1]]
	if len(b0.Citations) != 1 {
		t.Errorf("first text block citations = %d, want 1: %+v", len(b0.Citations), b0.Citations)
	} else if b0.Citations[0].URL != "https://example.com/shared" || b0.Citations[0].CitedText != "Alpha segment" {
		t.Errorf("first text block citation wrong: %+v", b0.Citations[0])
	}
	if len(b1.Citations) != 2 {
		t.Errorf("second text block citations = %d, want 2 (shared + other on segment 2): %+v", len(b1.Citations), b1.Citations)
	}
	_, secondMap := r227wCountCitations(b1.Citations)
	if secondMap["https://example.com/shared|Beta second"] != 1 || secondMap["https://example.com/other|Beta second"] != 1 {
		t.Errorf("second segment lost multi-source citations: %+v", b1.Citations)
	}
	for _, b := range []ir.Block{b0, b1} {
		for _, c := range b.Citations {
			if c.HasRange() {
				t.Errorf("Gemini citations must keep HasRange()==false (lock): %+v", c)
			}
		}
	}

	// Chat 非流式编码：annotations 的 start/end 相对拼接文本（rune 坐标），
	// 切出的正文必须等于对应被引片段。
	ic, _ := codec.Inbound(codec.ProtocolChatCompletions)
	enc, err := ic.EncodeResponse(resp)
	if err != nil {
		t.Fatalf("chat EncodeResponse: %v", err)
	}
	var cw struct {
		Choices []struct {
			Message struct {
				Content     string         `json:"content"`
				Annotations []r227wChatAnn `json:"annotations"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(enc, &cw); err != nil {
		t.Fatalf("chat body unmarshal: %v", err)
	}
	if len(cw.Choices) != 1 {
		t.Fatalf("expected 1 chat choice: %s", enc)
	}
	msg := cw.Choices[0].Message
	if len(msg.Annotations) != 3 {
		t.Errorf("chat annotations = %d, want 3 (unreferenced URL filtered): %+v", len(msg.Annotations), msg.Annotations)
	}
	runes := []rune(msg.Content)
	foundSeg1, foundSharedSeg2, foundOtherSeg2 := false, false, false
	for _, a := range msg.Annotations {
		uc := a.URLCitation
		if uc.StartIndex < 0 || uc.EndIndex < uc.StartIndex || uc.EndIndex > len(runes) {
			t.Errorf("annotation range out of bounds: %+v", uc)
			continue
		}
		sliced := string(runes[uc.StartIndex:uc.EndIndex])
		if sliced != uc.CitedText {
			t.Errorf("annotation slice %q != cited_text %q (%+v)", sliced, uc.CitedText, uc)
		}
		switch {
		case uc.URL == "https://example.com/shared" && uc.CitedText == "Alpha segment":
			foundSeg1 = true
			if uc.StartIndex != 0 || uc.EndIndex != utf8.RuneCountInString("Alpha segment") {
				t.Errorf("segment 1 range = [%d,%d), want [0,13)", uc.StartIndex, uc.EndIndex)
			}
		case uc.URL == "https://example.com/shared" && uc.CitedText == "Beta second":
			foundSharedSeg2 = true
		case uc.URL == "https://example.com/other" && uc.CitedText == "Beta second":
			foundOtherSeg2 = true
		}
	}
	if !foundSeg1 || !foundSharedSeg2 || !foundOtherSeg2 {
		t.Errorf("missing expected chat annotations (seg1=%v sharedSeg2=%v otherSeg2=%v): %s", foundSeg1, foundSharedSeg2, foundOtherSeg2, enc)
	}
}

// 流式：同一 URL 的两段不同被引正文不能被跨帧 URL 去重吞掉；重复携带的同一
// groundingMetadata 帧也不能重复发出相同 (URL, CitedText)。
func TestR227WGeminiMultiSegmentSameURLStreaming(t *testing.T) {
	oc, _ := codec.Outbound(codec.ProtocolGemini)
	dec := oc.NewStreamDecoder()

	f1 := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Alpha segment here. Beta second part."}]}}]}`
	f2 := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Alpha segment here. Beta second part."}]},"groundingMetadata":{` +
		`"groundingChunks":[{"web":{"uri":"https://example.com/shared","title":"Shared Source"}},{"web":{"uri":"https://example.com/other","title":"Other Source"}}],` +
		`"groundingSupports":[` +
		`{"segment":{"text":"Alpha segment"},"groundingChunkIndices":[0]},` +
		`{"segment":{"text":"Beta second"},"groundingChunkIndices":[0,1]}` +
		`]}}]}`
	f3 := `{"candidates":[{"index":0,"finishReason":"STOP","groundingMetadata":{` +
		`"groundingChunks":[{"web":{"uri":"https://example.com/shared","title":"Shared Source"}},{"web":{"uri":"https://example.com/other","title":"Other Source"}}],` +
		`"groundingSupports":[` +
		`{"segment":{"text":"Alpha segment"},"groundingChunkIndices":[0]},` +
		`{"segment":{"text":"Beta second"},"groundingChunkIndices":[0,1]}` +
		`]}}]}`

	var allCits []ir.Citation
	for _, f := range []string{f1, f2, f3} {
		evs, err := dec.Feed("", f)
		if err != nil {
			t.Fatalf("Feed: %v", err)
		}
		for _, ev := range evs {
			if ev.Type == ir.EvCitation {
				allCits = append(allCits, ev.Citations...)
			}
		}
	}
	for _, ev := range dec.Finish() {
		if ev.Type == ir.EvCitation {
			allCits = append(allCits, ev.Citations...)
		}
	}
	byURL, byURLCited := r227wCountCitations(allCits)
	if len(allCits) != 3 {
		t.Errorf("expected exactly 3 cross-frame deduped citations, got %d: %+v", len(allCits), allCits)
	}
	if byURL["https://example.com/shared"] != 2 {
		t.Errorf("same URL cited by 2 different segments should yield 2 citations, got %d", byURL["https://example.com/shared"])
	}
	if byURLCited["https://example.com/shared|Alpha segment"] != 1 ||
		byURLCited["https://example.com/shared|Beta second"] != 1 ||
		byURLCited["https://example.com/other|Beta second"] != 1 {
		t.Errorf("segment-level citation pairs wrong: %+v", byURLCited)
	}
}

func TestR227WPositiveGeminiBareSourcesStillDedupeByURL(t *testing.T) {
	oc, _ := codec.Outbound(codec.ProtocolGemini)
	ld := oc.(codec.LossyResponseDecoder)
	body := []byte(`{"candidates":[{"index":0,"content":{"parts":[{"text":"ok"}]},` +
		`"citationMetadata":{"citationSources":[{"uri":"https://dup.example"},{"uri":"https://second.example"}]},` +
		`"groundingMetadata":{"groundingChunks":[{"web":{"uri":"https://dup.example","title":"T"}},{"web":{"uri":"https://second.example","title":"T2"}}]},` +
		`"urlContextMetadata":{"urlMetadata":[{"retrievedUrl":"https://dup.example","urlRetrievalStatus":"SUCCESS"},{"retrievedUrl":"https://bad.example","urlRetrievalStatus":"PAYWALL"}]}}]}`)
	resp, _, err := ld.DecodeResponseLossy(body)
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	var all []ir.Citation
	for _, b := range resp.Content {
		if b.Type == ir.BlockText {
			all = append(all, b.Citations...)
		}
	}
	if len(all) != 2 {
		t.Fatalf("expected 2 deduped bare URLs, got %d: %+v", len(all), all)
	}
	if all[0].URL != "https://dup.example" || all[1].URL != "https://second.example" {
		t.Errorf("bare URL order changed: %+v", all)
	}
	if all[0].HasRange() || all[1].HasRange() {
		t.Errorf("bare URLs must not carry ranges")
	}
}

func TestR227WPositiveGeminiUnreferencedFilteredAndAnthropicCitationEncoded(t *testing.T) {
	oc, _ := codec.Outbound(codec.ProtocolGemini)
	ld := oc.(codec.LossyResponseDecoder)
	body := []byte(`{"candidates":[{"index":0,"content":{"parts":[{"text":"Paris is the capital of France."}]},"groundingMetadata":{` +
		`"groundingChunks":[{"web":{"uri":"https://example.com/paris","title":"Paris"}},{"web":{"uri":"https://example.com/unref","title":"U"}}],` +
		`"groundingSupports":[{"segment":{"text":"Paris is the capital"},"groundingChunkIndices":[0]}]}}]}`)
	resp, _, err := ld.DecodeResponseLossy(body)
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	var cs []ir.Citation
	for _, b := range resp.Content {
		if b.Type == ir.BlockText {
			cs = append(cs, b.Citations...)
		}
	}
	if len(cs) != 1 || cs[0].URL != "https://example.com/paris" || cs[0].CitedText != "Paris is the capital" || cs[0].HasRange() {
		t.Fatalf("single support citation mismatch: %+v", cs)
	}
	antIc, _ := codec.Inbound(codec.ProtocolAnthropic)
	ab, err := antIc.EncodeResponse(resp)
	if err != nil {
		t.Fatalf("anthropic EncodeResponse: %v", err)
	}
	var aw struct {
		Content []struct {
			Type      string `json:"type"`
			Citations []struct {
				Type      string `json:"type"`
				URL       string `json:"url"`
				CitedText string `json:"cited_text"`
			} `json:"citations"`
		} `json:"content"`
	}
	if err := json.Unmarshal(ab, &aw); err != nil {
		t.Fatalf("anthropic body unmarshal: %v", err)
	}
	total := 0
	for _, c := range aw.Content {
		total += len(c.Citations)
	}
	if total != 1 {
		t.Fatalf("expected 1 anthropic citation, got %d: %s", total, ab)
	}
}
