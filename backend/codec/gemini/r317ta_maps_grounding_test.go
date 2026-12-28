// Placement: backend/codec/gemini/r317ta_maps_grounding_test.go
// Package: gemini (internal test package, same as citations_test.go)
//
// Lane A (W21): Gemini grounding with Google Maps. 官方 groundingChunks 除
// web / retrievedContext 外还有 maps（google-genai GroundingChunk.maps /
// types.GoogleMaps，字段 uri/title/place_id 等）。此前 wireGroundingChunk 只建模
// web/retrievedContext，maps 块被 json.Unmarshal 静默吞掉——地点来源的 URI/标题
// 整段蒸发，IR Citation 槽位（chat annotations / anthropic citations 都填它）在
// gemini→maps 这一路恒空且无注记，与 web/retrievedContext 都已采集的纪律不一致。
// 以下钉住 maps 来源进 ir.Citation（URL+标题、Portable）、groundingSupports 补
// CitedText 并过滤未引用 maps 块、流式同判，以及 web 控制组不受影响。
package gemini

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// r317taCitations 返回响应里第一个文本块携带的引用。
func r317taCitations(t *testing.T, resp *ir.Response) []ir.Citation {
	t.Helper()
	for _, b := range resp.Content {
		if b.Type == ir.BlockText {
			return b.Citations
		}
	}
	return nil
}

// 非流式：maps 接地来源（uri+title）映进文本块 Citations，可移植、无丢弃注记。
func TestR317TAMapsGroundingNonStreaming(t *testing.T) {
	body := []byte(`{"candidates":[{"index":0,"content":{"parts":[{"text":"The Eiffel Tower is in Paris."}]},` +
		`"groundingMetadata":{"groundingChunks":[{"maps":{"uri":"https://maps.google.com/?cid=12345","title":"Eiffel Tower"}}]}}],` +
		`"usageMetadata":{"candidatesTokenCount":8}}`)
	resp, notes, err := DecodeResponseLossy(body)
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	cs := r317taCitations(t, resp)
	if len(cs) != 1 {
		t.Fatalf("maps 引用数 = %d, want 1: %+v", len(cs), cs)
	}
	if cs[0].URL != "https://maps.google.com/?cid=12345" || cs[0].Title != "Eiffel Tower" {
		t.Errorf("maps 引用内容不对: %+v", cs[0])
	}
	if !cs[0].Portable() {
		t.Errorf("带 URL 的 maps 引用应可移植: %+v", cs[0])
	}
	for _, n := range notes {
		if strings.Contains(n, "citation") {
			t.Errorf("成功保全时不应有丢弃注记: %q", n)
		}
	}
}

// 非流式：maps + groundingSupports 补 CitedText，并过滤未被引用的 maps 块。
func TestR317TAMapsGroundingSupportsCitedText(t *testing.T) {
	body := []byte(`{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"The Eiffel Tower is in Paris. It is tall."}]},` +
		`"finishReason":"STOP","groundingMetadata":{"groundingChunks":[` +
		`{"maps":{"uri":"https://maps.google.com/?cid=111","title":"Eiffel Tower"}},` +
		`{"maps":{"uri":"https://maps.google.com/?cid=222","title":"Unreferenced Place"}}],` +
		`"groundingSupports":[{"segment":{"text":"The Eiffel Tower is in Paris"},"groundingChunkIndices":[0]}]}}]}`)
	resp, _, err := DecodeResponseLossy(body)
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	cs := r317taCitations(t, resp)
	if len(cs) != 1 {
		t.Fatalf("未引用的 maps 块应被过滤，剩 1 条，得到 %d: %+v", len(cs), cs)
	}
	if cs[0].URL != "https://maps.google.com/?cid=111" || cs[0].Title != "Eiffel Tower" {
		t.Errorf("maps 引用映射不对: %+v", cs[0])
	}
	if cs[0].CitedText != "The Eiffel Tower is in Paris" {
		t.Errorf("groundingSupports 应补 CitedText: %+v", cs[0])
	}
	if cs[0].HasRange() {
		t.Errorf("字节偏移不应携带为 IR rune 范围: %+v", cs[0])
	}
}

// 流式：maps 来源随收尾帧到达，聚合后落进 Citations（与非流式同判）。
func TestR317TAMapsGroundingStreaming(t *testing.T) {
	dec := newStreamDecoder()
	var agg ir.Aggregator
	feed := func(data string) {
		evs, err := dec.Feed("", data)
		if err != nil {
			t.Fatalf("Feed: %v", err)
		}
		for _, ev := range evs {
			agg.Add(ev)
		}
	}
	feed(`{"candidates":[{"content":{"parts":[{"text":"The Eiffel Tower is in Paris."}]}}]}`)
	feed(`{"candidates":[{"content":{"parts":[{"text":"The Eiffel Tower is in Paris."}]},"finishReason":"STOP",` +
		`"groundingMetadata":{"groundingChunks":[{"maps":{"uri":"https://maps.google.com/?cid=12345","title":"Eiffel Tower"}}]}}]}`)
	for _, ev := range dec.Finish() {
		agg.Add(ev)
	}
	cs := r317taCitations(t, agg.Response())
	if len(cs) != 1 || cs[0].URL != "https://maps.google.com/?cid=12345" || cs[0].Title != "Eiffel Tower" {
		t.Fatalf("流式 maps 引用保全不对: %+v", cs)
	}
	if !cs[0].Portable() {
		t.Errorf("流式 maps 引用应可移植: %+v", cs[0])
	}
}

// 控制组：web 接地来源仍正常保全（修复不影响既有路径）。
func TestR317TAWebGroundingControl(t *testing.T) {
	body := []byte(`{"candidates":[{"index":0,"content":{"parts":[{"text":"answer"}]},` +
		`"groundingMetadata":{"groundingChunks":[{"web":{"uri":"https://example.com/a","title":"A"}}]}}]}`)
	resp, _, err := DecodeResponseLossy(body)
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	cs := r317taCitations(t, resp)
	if len(cs) != 1 || cs[0].URL != "https://example.com/a" || cs[0].Title != "A" {
		t.Fatalf("web 控制组引用不对: %+v", cs)
	}
}

// 控制组：无任何接地来源时不产生引用、不产生引用注记。
func TestR317TANoGroundingControl(t *testing.T) {
	body := []byte(`{"candidates":[{"index":0,"content":{"parts":[{"text":"plain"}]}}]}`)
	resp, notes, err := DecodeResponseLossy(body)
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	if len(r317taCitations(t, resp)) != 0 {
		t.Errorf("无接地来源时不应有引用")
	}
	for _, n := range notes {
		if strings.Contains(n, "citation") {
			t.Errorf("无接地来源时不应有引用注记: %q", n)
		}
	}
}
