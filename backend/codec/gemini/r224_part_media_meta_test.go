package gemini_test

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

func r224GeminiReqParts(t *testing.T, req *ir.Request) ([]any, []string) {
	t.Helper()
	oc, ok := codec.Outbound("gemini")
	if !ok {
		t.Fatal("gemini outbound not registered")
	}
	body, notes, err := oc.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("gemini encode: %v", err)
	}
	var w struct {
		Contents []struct {
			Parts []map[string]any `json:"parts"`
		} `json:"contents"`
	}
	if err := json.Unmarshal(body, &w); err != nil {
		t.Fatalf("unmarshal gemini body: %v body=%s", err, body)
	}
	if len(w.Contents) == 0 {
		t.Fatalf("no contents in gemini body: %s", body)
	}
	parts := make([]any, 0, len(w.Contents[0].Parts))
	for _, p := range w.Contents[0].Parts {
		parts = append(parts, p)
	}
	return parts, notes
}

func TestR224GeminiPerPartVideoAndResolutionRoundTrip(t *testing.T) {
	body := `{"model":"gemini-3-pro-preview","contents":[{"role":"user","parts":[` +
		`{"inlineData":{"mimeType":"video/mp4","data":"AAAA"},"videoMetadata":{"fps":2,"startOffset":"5s","endOffset":"10.5s"},"mediaResolution":{"level":"MEDIA_RESOLUTION_LOW","numTokens":64}},` +
		`{"fileData":{"mimeType":"video/mp4","fileUri":"https://cdn.example.com/v.mp4"},"media_resolution":{"level":"MEDIA_RESOLUTION_HIGH","num_tokens":128}}` +
		`]}]}`
	ic, _ := codec.Inbound("gemini")
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("gemini decode: %v", err)
	}

	parts, notes := r224GeminiReqParts(t, req)
	if len(parts) != 2 {
		t.Fatalf("want 2 parts, got %d body parts=%v", len(parts), parts)
	}
	p0, _ := parts[0].(map[string]any)
	p1, _ := parts[1].(map[string]any)

	vm0, _ := p0["videoMetadata"].(map[string]any)
	if vm0 == nil {
		t.Errorf("part0 videoMetadata dropped (notes=%v)", notes)
	} else {
		if vm0["fps"] != float64(2) {
			t.Errorf("part0 videoMetadata.fps = %v, want 2", vm0["fps"])
		}
		if vm0["startOffset"] != "5s" {
			t.Errorf("part0 videoMetadata.startOffset = %v, want \"5s\"", vm0["startOffset"])
		}
		if vm0["endOffset"] != "10.5s" {
			t.Errorf("part0 videoMetadata.endOffset = %v, want \"10.5s\"", vm0["endOffset"])
		}
	}
	mr0, _ := p0["mediaResolution"].(map[string]any)
	if mr0 == nil {
		t.Errorf("part0 mediaResolution dropped (notes=%v)", notes)
	} else {
		if mr0["level"] != "MEDIA_RESOLUTION_LOW" || mr0["numTokens"] != float64(64) {
			t.Errorf("part0 mediaResolution = %v, want LOW numTokens=64", mr0)
		}
	}

	mr1, _ := p1["mediaResolution"].(map[string]any)
	if mr1 == nil {
		t.Errorf("part1 snake media_resolution dropped")
	} else {
		if mr1["level"] != "MEDIA_RESOLUTION_HIGH" || mr1["numTokens"] != float64(128) {
			t.Errorf("part1 mediaResolution = %v, want HIGH numTokens=128", mr1)
		}
		if _, leaked := mr1["num_tokens"]; leaked {
			t.Errorf("part1 mediaResolution leaked snake num_tokens key: %v", mr1)
		}
	}
	if _, stamped := p1["videoMetadata"]; stamped {
		t.Errorf("part1 without videoMetadata got stamped: %v", p1)
	}

	// Clone 后仍保留（换目标重试路径 Clone 请求）。
	cloneParts, _ := r224GeminiReqParts(t, req.Clone())
	cp0, _ := cloneParts[0].(map[string]any)
	if _, ok := cp0["videoMetadata"].(map[string]any); !ok {
		t.Errorf("Clone lost part0 videoMetadata: %v", cp0)
	}
}

func TestR224GeminiPartMediaResolutionCamelWinsAndObjectOffset(t *testing.T) {
	body := `{"model":"gemini-3-pro-preview","contents":[{"role":"user","parts":[` +
		`{"inlineData":{"mimeType":"video/mp4","data":"AAAA"},"videoMetadata":{"startOffset":{"seconds":5},"endOffset":"9s"},"mediaResolution":{"level":"MEDIA_RESOLUTION_HIGH"},"media_resolution":{"level":"MEDIA_RESOLUTION_LOW"}}` +
		`]}]}`
	ic, _ := codec.Inbound("gemini")
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("gemini decode: %v", err)
	}
	parts, _ := r224GeminiReqParts(t, req)
	p0, _ := parts[0].(map[string]any)
	mr, _ := p0["mediaResolution"].(map[string]any)
	if mr == nil || mr["level"] != "MEDIA_RESOLUTION_HIGH" {
		t.Errorf("camelCase mediaResolution did not win over media_resolution: %v", p0)
	}
	vm, _ := p0["videoMetadata"].(map[string]any)
	off, _ := vm["startOffset"].(map[string]any)
	if off == nil || off["seconds"] != float64(5) {
		t.Errorf("object-form startOffset duration not preserved verbatim: %v", vm)
	}
	if vm["endOffset"] != "9s" {
		t.Errorf("string endOffset not preserved: %v", vm)
	}
}

func TestR224GeminiPerPartMetaCrossFamilyLossNoted(t *testing.T) {
	body := `{"model":"gemini-3-pro-preview","contents":[{"role":"user","parts":[` +
		`{"inlineData":{"mimeType":"image/png","data":"AAAA"},"mediaResolution":{"level":"MEDIA_RESOLUTION_LOW","numTokens":280}}` +
		`]}]}`
	ic, _ := codec.Inbound("gemini")
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("gemini decode: %v", err)
	}
	chatOut, _ := codec.Outbound("chat_completions")
	_, notes, err := chatOut.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("chat encode: %v", err)
	}
	if !strings.Contains(strings.Join(notes, "\n"), "videoMetadata/mediaResolution") {
		t.Errorf("cross-family loss of part mediaResolution/videoMetadata not reported in notes: %v", notes)
	}
}

// 正控 1：普通无元数据媒体 part 往返不合成 videoMetadata / mediaResolution，也无多余 note。
func TestR224GeminiPlainMediaOmitsPerPartMetaControl(t *testing.T) {
	body := `{"model":"gemini-3-pro-preview","contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"image/png","data":"AAAA"}}]}]}`
	ic, _ := codec.Inbound("gemini")
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("gemini decode: %v", err)
	}
	parts, notes := r224GeminiReqParts(t, req)
	if len(parts) != 1 {
		t.Fatalf("want 1 part, got %v", parts)
	}
	p0, _ := parts[0].(map[string]any)
	if p0["inlineData"] == nil {
		t.Fatalf("inlineData lost: %v", p0)
	}
	if _, ok := p0["videoMetadata"]; ok {
		t.Errorf("plain media part synthesized videoMetadata: %v", p0)
	}
	if _, ok := p0["mediaResolution"]; ok {
		t.Errorf("plain media part synthesized mediaResolution: %v", p0)
	}
	if len(notes) != 0 {
		t.Errorf("unexpected notes on plain media roundtrip: %v", notes)
	}
}

// 正控 2：文本 part 与跨族普通媒体块永远不被打上 part 媒体元数据。
func TestR224GeminiTextPartNeverStampedWithMediaMetaControl(t *testing.T) {
	req := &ir.Request{
		Model: "gemini-3-pro-preview",
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{
			{Type: ir.BlockText, Text: "describe"},
			{Type: ir.BlockImage, Media: &ir.Media{MediaType: "image/png", Data: "AAAA"}},
		}}},
	}
	parts, _ := r224GeminiReqParts(t, req)
	if len(parts) != 2 {
		t.Fatalf("want 2 parts, got %v", parts)
	}
	for i, raw := range parts {
		m, _ := raw.(map[string]any)
		if _, ok := m["videoMetadata"]; ok {
			t.Errorf("part %d got videoMetadata: %v", i, m)
		}
		if _, ok := m["mediaResolution"]; ok {
			t.Errorf("part %d got mediaResolution: %v", i, m)
		}
	}
	p0, _ := parts[0].(map[string]any)
	if p0["text"] != "describe" {
		t.Errorf("text part altered: %v", p0)
	}
}

// 正控 3：未建模 part 种类（executableCode）仍按 BlockOpaque 原样回放，不受 knownPartKeys 扩充影响。
func TestR224GeminiUnmodeledPartStillOpaqueRoundTripControl(t *testing.T) {
	body := `{"model":"gemini-2.5-pro","contents":[{"role":"model","parts":[{"executableCode":{"language":"PYTHON","code":"print(1)"}}]}]}`
	ic, _ := codec.Inbound("gemini")
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("gemini decode: %v", err)
	}
	parts, _ := r224GeminiReqParts(t, req)
	if len(parts) != 1 {
		t.Fatalf("want 1 opaque part, got %v", parts)
	}
	p0, _ := parts[0].(map[string]any)
	ec, _ := p0["executableCode"].(map[string]any)
	if ec == nil || ec["code"] != "print(1)" {
		t.Errorf("executableCode opaque part not replayed verbatim: %v", p0)
	}
}
