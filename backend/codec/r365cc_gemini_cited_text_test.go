// Placement: backend/codec/r365cc_gemini_cited_text_test.go
// Package: codec_test (external test package in backend/codec/)
// W37 Lane C — gemini 出站可移植引用被引原文 cited_text 静默丢失注记。
package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// r365ccCitedTextNote 是 gemini 出站「被引原文 cited_text 丢失」注记的判别片段。
// 只匹配这条注记独有的措辞，避免与整条引用丢弃（CitationDropNote）等混淆。
const r365ccCitedTextNote = "cited passage (cited_text)"

// r365ccChatCiteBody 造一份 chat_completions 非流式响应，正文里带一条
// url_citation。citedText 非空时携带 cited_text/start_index/end_index；为空时
// 只带 url/title（对照组：投影到 gemini uri/title 无损失，不应报注记）。
func r365ccChatCiteBody(citedText string) []byte {
	ann := map[string]any{
		"type": "url_citation",
		"url_citation": map[string]any{
			"url":   "https://example.com/fr",
			"title": "France Wiki",
		},
	}
	if citedText != "" {
		uc := ann["url_citation"].(map[string]any)
		uc["cited_text"] = citedText
		uc["start_index"] = 25
		uc["end_index"] = 30
	}
	body := map[string]any{
		"id":      "chatcmpl-Wx9kLm2pQ7",
		"object":  "chat.completion",
		"created": 1700000000,
		"model":   "gpt-4o",
		"choices": []any{map[string]any{
			"index": 0,
			"message": map[string]any{
				"role":        "assistant",
				"content":     "The capital of France is Paris.",
				"annotations": []any{ann},
			},
			"finish_reason": "stop",
		}},
		"usage": map[string]any{"prompt_tokens": 5, "completion_tokens": 8, "total_tokens": 13},
	}
	b, err := json.Marshal(body)
	if err != nil {
		panic(err)
	}
	return b
}

// r365ccGeminiCiteSources 解出 gemini 非流式响应体里 candidates[0].
// citationMetadata.citationSources，逐条返回其字段键集合，用于断言被引原文
// 这一维确实没落到线上（只有 uri/title）。
func r365ccGeminiCiteSources(t *testing.T, body []byte) []map[string]any {
	t.Helper()
	var wire struct {
		Candidates []struct {
			CitationMetadata struct {
				CitationSources []map[string]any `json:"citationSources"`
			} `json:"citationMetadata"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		t.Fatalf("unmarshal gemini body: %v\n%s", err, body)
	}
	if len(wire.Candidates) == 0 {
		t.Fatalf("gemini body has no candidates: %s", body)
	}
	return wire.Candidates[0].CitationMetadata.CitationSources
}

// r365ccFindNote 返回 notes 里含判别片段的那条注记（找不到返回空串）。
func r365ccFindNote(notes []string) string {
	for _, n := range notes {
		if strings.Contains(n, r365ccCitedTextNote) {
			return n
		}
	}
	return ""
}

// r365ccDecodeChat 把 chat 响应解成 IR，并 sanity 断言引用确实带 cited_text。
func r365ccDecodeChat(t *testing.T, body []byte, wantCited string) *ir.Response {
	t.Helper()
	oc, ok := codec.Outbound("chat_completions")
	if !ok {
		t.Fatal("chat_completions outbound codec not registered")
	}
	resp, err := oc.DecodeResponse(body)
	if err != nil {
		t.Fatalf("decode chat response: %v", err)
	}
	var found bool
	for _, b := range resp.Content {
		for _, c := range b.Citations {
			if c.URL == "https://example.com/fr" {
				found = true
				if c.CitedText != wantCited {
					t.Fatalf("IR citation cited_text = %q, want %q", c.CitedText, wantCited)
				}
			}
		}
	}
	if !found {
		t.Fatalf("IR response missing the url_citation: %+v", resp.Content)
	}
	return resp
}

// r365ccEncodeGemini 走公开 LossyResponseEncoder 出口把 IR 编成 gemini 客户端
// 非流式响应，返回线上体与注记。
func r365ccEncodeGemini(t *testing.T, resp *ir.Response) ([]byte, []string) {
	t.Helper()
	ic, ok := codec.Inbound("gemini")
	if !ok {
		t.Fatal("gemini inbound codec not registered")
	}
	le, ok := ic.(codec.LossyResponseEncoder)
	if !ok {
		t.Fatal("gemini inbound does not implement LossyResponseEncoder")
	}
	body, notes, err := le.EncodeResponseLossy(resp)
	if err != nil {
		t.Fatalf("gemini EncodeResponseLossy: %v", err)
	}
	return body, notes
}

// TestR365CCGeminiCitedTextNonStream chat→gemini 非流式：可移植引用带
// cited_text，投影成 citationSources 只剩 uri/title，被引原文不可恢复地丢失，
// 必须报出注记（规则 a：真实丢失要报）。同时验证线上确实没有 cited_text 维。
func TestR365CCGeminiCitedTextNonStream(t *testing.T) {
	resp := r365ccDecodeChat(t, r365ccChatCiteBody("Paris"), "Paris")
	body, notes := r365ccEncodeGemini(t, resp)

	sources := r365ccGeminiCiteSources(t, body)
	if len(sources) != 1 {
		t.Fatalf("want 1 citationSource, got %d: %s", len(sources), body)
	}
	src := sources[0]
	if src["uri"] != "https://example.com/fr" || src["title"] != "France Wiki" {
		t.Fatalf("citationSource lost uri/title: %+v", src)
	}
	if _, has := src["cited_text"]; has {
		t.Fatalf("gemini citationSources unexpectedly carries cited_text: %+v", src)
	}

	note := r365ccFindNote(notes)
	if note == "" {
		t.Fatalf("gemini silently dropped cited_text without a note; notes=%v body=%s", notes, body)
	}
	if !strings.Contains(note, "from 1 citation(s)") {
		t.Errorf("cited_text note should count 1 citation, got: %q", note)
	}
}

// TestR365CCGeminiNoCitedTextNoNote 对照组：引用不带 cited_text 时，投影到
// uri/title 无损失，不应报被引原文丢失注记（避免假阳性）。pre/post 均须 PASS。
func TestR365CCGeminiNoCitedTextNoNote(t *testing.T) {
	resp := r365ccDecodeChat(t, r365ccChatCiteBody(""), "")
	body, notes := r365ccEncodeGemini(t, resp)
	if len(r365ccGeminiCiteSources(t, body)) != 1 {
		t.Fatalf("control: want 1 citationSource: %s", body)
	}
	if note := r365ccFindNote(notes); note != "" {
		t.Fatalf("control: unexpected cited_text drop note for a citation without cited_text: %q (all=%v)", note, notes)
	}
}

// TestR365CCGeminiSameFamilyCitedText gemini→gemini 同族往返：入站从
// groundingSupports.segment.text 解出 cited_text，出站却又把它丢成 uri/title，
// 同族也保不住被引原文，必须报注记。
func TestR365CCGeminiSameFamilyCitedText(t *testing.T) {
	raw := []byte(`{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"The capital of France is Paris."}]},"finishReason":"STOP","groundingMetadata":{"groundingChunks":[{"web":{"uri":"https://example.com/fr","title":"France Wiki"}}],"groundingSupports":[{"segment":{"text":"Paris","startIndex":25,"endIndex":30,"partIndex":0},"groundingChunkIndices":[0]}]}}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`)
	oc, _ := codec.Outbound("gemini")
	resp, err := oc.DecodeResponse(raw)
	if err != nil {
		t.Fatalf("decode gemini response: %v", err)
	}
	var cited string
	for _, b := range resp.Content {
		for _, c := range b.Citations {
			if c.URL == "https://example.com/fr" {
				cited = c.CitedText
			}
		}
	}
	if cited != "Paris" {
		t.Fatalf("gemini inbound did not recover cited_text from groundingSupports: %q", cited)
	}
	body, notes := r365ccEncodeGemini(t, resp)
	if len(r365ccGeminiCiteSources(t, body)) != 1 {
		t.Fatalf("same-family: want 1 citationSource: %s", body)
	}
	if note := r365ccFindNote(notes); note == "" {
		t.Fatalf("gemini→gemini silently dropped cited_text without a note; notes=%v body=%s", notes, body)
	}
}

// r365ccStreamNotes 用公开 StreamEncoder 出口驱动 gemini 流式编码器：正文增量
// 置 sawText，再喂一条 EvCitation，收尾后取 StreamNotes。citedText 控制是否带
// 被引原文。返回拼接后的线上帧与注记。
func r365ccStreamNotes(t *testing.T, citedText string) (string, []string) {
	t.Helper()
	ic, _ := codec.Inbound("gemini")
	enc := ic.NewStreamEncoder(nil)
	var sb strings.Builder
	feed := func(ev ir.Event) {
		frames, err := enc.Encode(ev)
		if err != nil {
			t.Fatalf("gemini stream Encode %s: %v", ev.Type, err)
		}
		for _, f := range frames {
			sb.Write(f)
		}
	}
	feed(ir.Event{Type: ir.EvMessageStart, MessageID: "msg-Wx9kLm2pQ7", Model: "gemini-2.5-flash"})
	feed(ir.Event{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockText}})
	feed(ir.Event{Type: ir.EvTextDelta, Index: 0, Text: "The capital of France is Paris."})
	c := ir.Citation{URL: "https://example.com/fr", Title: "France Wiki", Start: 25, End: 30}
	if citedText != "" {
		c.CitedText = citedText
	}
	feed(ir.Event{Type: ir.EvCitation, Index: 0, Citations: []ir.Citation{c}})
	feed(ir.Event{Type: ir.EvBlockStop, Index: 0})
	feed(ir.Event{Type: ir.EvMessageDelta, StopReason: ir.StopEndTurn})
	for _, f := range enc.Finish() {
		sb.Write(f)
	}
	sn, ok := enc.(codec.StreamNotes)
	if !ok {
		t.Fatal("gemini stream encoder does not implement StreamNotes")
	}
	return sb.String(), sn.Notes()
}

// TestR365CCGeminiCitedTextStream 流式路径与非流式同口径（规则 b）：带
// cited_text 的引用流式投影到 gemini 也丢被引原文，Notes() 必须报注记。
func TestR365CCGeminiCitedTextStream(t *testing.T) {
	wire, notes := r365ccStreamNotes(t, "Paris")
	if !strings.Contains(wire, "https://example.com/fr") {
		t.Fatalf("stream wire missing citation uri: %s", wire)
	}
	if strings.Contains(wire, `"cited_text"`) {
		t.Fatalf("gemini stream wire unexpectedly carries cited_text: %s", wire)
	}
	note := r365ccFindNote(notes)
	if note == "" {
		t.Fatalf("gemini stream silently dropped cited_text without a note; notes=%v wire=%s", notes, wire)
	}
	if !strings.Contains(note, "from 1 citation(s)") {
		t.Errorf("stream cited_text note should count 1 citation, got: %q", note)
	}
}

// TestR365CCGeminiStreamNoCitedTextNoNote 流式对照组：无 cited_text 不报注记。
func TestR365CCGeminiStreamNoCitedTextNoNote(t *testing.T) {
	_, notes := r365ccStreamNotes(t, "")
	if note := r365ccFindNote(notes); note != "" {
		t.Fatalf("stream control: unexpected cited_text drop note: %q (all=%v)", note, notes)
	}
}
