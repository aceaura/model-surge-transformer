// Placement: backend/codec/ (external test package codec_test)
// Package: codec_test
// Lane C — anthropic 响应 text 块 web_search_result_location 引用的被引原文
// cited_text 跨族投影到 responses 客户端：url_citation 只有 url/title/偏移量，
// 没有 cited_text 槽位。被引原文能在输出正文里唯一定位时，客户端按偏移量切片
// 即可还原，不算丢失；定位不了（托管搜索引的是外部网页原文，模型常改写而非
// 逐字引用）时偏移量留零值，被引原文这一维彻底蒸发，此前既无注记也无报错。
// gemini 出站同维丢失已有注记（citationSources 只有 uri/title），responses
// 这一侧此前静默。本测试钉住「不可还原的 cited_text 必须报损」与「可还原的
// 不误报」两条口径，非流式与流式双通道。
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

// r455b3cCitedTextNote 是被引原文丢失注记的判别片段，与 gemini 同维注记共用
// 概念指纹；本测试只走 responses 入站出口，不会与 gemini 注记混淆。
const r455b3cCitedTextNote = "cited passage (cited_text)"

// r455b3cAnthropicBody 造一份 anthropic 非流式响应，text 块带一条托管搜索
// 引用（web_search_result_location）。citedText 是外部网页被引原文，text 是
// 模型自己的回答正文——两者刻意不同源，用于覆盖「正文里定位不到被引原文」。
func r455b3cAnthropicBody(t *testing.T, text, citedText string) []byte {
	t.Helper()
	body := map[string]any{
		"id":    "msg_Wx9kLm2pQ7",
		"type":  "message",
		"role":  "assistant",
		"model": "claude-sonnet-4-5",
		"content": []any{map[string]any{
			"type": "text",
			"text": text,
			"citations": []any{map[string]any{
				"type":            "web_search_result_location",
				"url":             "https://example.com/fr",
				"title":           "France Wiki",
				"cited_text":      citedText,
				"encrypted_index": "Eo8CCnEIBxgCIiQabc",
			}},
		}},
		"stop_reason": "end_turn",
		"usage":       map[string]any{"input_tokens": 10, "output_tokens": 8},
	}
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal anthropic body: %v", err)
	}
	return b
}

// r455b3cDecode 把 anthropic 上游响应解成 IR，并 sanity 断言引用确实带
// cited_text 与 URL（可移植），保证夹具本身有效。
func r455b3cDecode(t *testing.T, body []byte) *ir.Response {
	t.Helper()
	oc, ok := codec.Outbound("anthropic")
	if !ok {
		t.Fatal("anthropic outbound codec not registered")
	}
	resp, err := oc.DecodeResponse(body)
	if err != nil {
		t.Fatalf("decode anthropic response: %v", err)
	}
	var found bool
	for _, b := range resp.Content {
		for _, c := range b.Citations {
			if c.URL == "https://example.com/fr" {
				found = true
				if c.CitedText == "" {
					t.Fatalf("fixture citation lost cited_text at decode: %+v", c)
				}
			}
		}
	}
	if !found {
		t.Fatalf("IR response missing the web_search citation: %+v", resp.Content)
	}
	return resp
}

// r455b3cResponsesNotes 走公开 LossyResponseEncoder 出口把 IR 编成 responses
// 客户端非流式响应，返回注记。
func r455b3cResponsesNotes(t *testing.T, resp *ir.Response) []string {
	t.Helper()
	ic, ok := codec.Inbound("responses")
	if !ok {
		t.Fatal("responses inbound codec not registered")
	}
	le, ok := ic.(codec.LossyResponseEncoder)
	if !ok {
		t.Fatal("responses inbound does not implement LossyResponseEncoder")
	}
	_, notes, err := le.EncodeResponseLossy(resp)
	if err != nil {
		t.Fatalf("responses EncodeResponseLossy: %v", err)
	}
	return notes
}

func r455b3cHasNote(notes []string) bool {
	for _, n := range notes {
		if strings.Contains(n, r455b3cCitedTextNote) {
			return true
		}
	}
	return false
}

// 非流式：被引原文在正文里定位不到 → 必须报损（此前静默）。
func TestR455B3CResponsesCitedTextNonStream(t *testing.T) {
	resp := r455b3cDecode(t, r455b3cAnthropicBody(t,
		"The capital of France is Paris.",
		"Paris is the capital and most populous city of France."))
	notes := r455b3cResponsesNotes(t, resp)
	if !r455b3cHasNote(notes) {
		t.Errorf("unrecoverable cited_text dropped silently into responses: notes=%v", notes)
	}
}

// 对照组：被引原文能在正文里唯一定位 → 客户端按偏移量可还原，不得误报。
func TestR455B3CResponsesCitedTextRecoverableSilent(t *testing.T) {
	resp := r455b3cDecode(t, r455b3cAnthropicBody(t,
		"北京今天晴，明天有雨。", "明天有雨"))
	notes := r455b3cResponsesNotes(t, resp)
	if r455b3cHasNote(notes) {
		t.Errorf("recoverable cited_text must not be reported as lost: notes=%v", notes)
	}
}

// 流式：引用增量在正文之后抵达，被引原文定位不到 → Notes() 必须报损。
func TestR455B3CResponsesCitedTextStream(t *testing.T) {
	events := []ir.Event{
		{Type: ir.EvMessageStart, MessageID: "msg_Wx9kLm2pQ7", Model: "claude-sonnet-4-5"},
		{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockText}},
		{Type: ir.EvTextDelta, Index: 0, Text: "The capital of France is Paris."},
		{Type: ir.EvCitation, Index: 0, Citations: []ir.Citation{{
			URL: "https://example.com/fr", Title: "France Wiki",
			CitedText: "Paris is the capital and most populous city of France.",
			WireType:  "web_search_result_location",
		}}},
		{Type: ir.EvBlockStop, Index: 0},
		{Type: ir.EvMessageStop},
	}
	_, notes := renderStreamNotes(t, "responses", events)
	if !r455b3cHasNote(notes) {
		t.Errorf("stream unrecoverable cited_text dropped silently into responses: notes=%v", notes)
	}
}
