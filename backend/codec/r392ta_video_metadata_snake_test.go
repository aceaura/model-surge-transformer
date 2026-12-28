// Placement: backend/codec/r392ta_video_metadata_snake_test.go
// Package: codec_test (external test package; blank-imports the four families
// for registry).
//
// gemini 请求入站对 Part.videoMetadata 的内层 Duration 键只认 camelCase 的
// startOffset/endOffset。官方 google-genai Python SDK（3.12.0 MockTransport
// 真实抓包）顶层外键发 camelCase 的 videoMetadata，但内层按 model_dump 原样发
// {"fps":2.0,"start_offset":"5s","end_offset":"10s"}（蛇形）。只认 camelCase 会让
// 裁剪区间 start_offset/end_offset 整段静默丢失：同族往返只剩 fps，模型看到整段
// 视频而非客户端指定的片段，且无任何注记。顶层蛇形 video_metadata（客户端直接拿
// types.Content.model_dump() 当 contents 发）落在带媒体内容的 part 上时 likewise
// 被当作未知键静默吞掉。修复后：内层 start_offset/end_offset 与顶层 video_metadata
// 双名兼容（camelCase 优先，与 wirePartMediaResolution.num_tokens 同口径），同族
// 往返保全裁剪区间（出站归一为 camelCase），跨族由既有 videoMetadata/mediaResolution
// 维度注记报损。对照组钉住 camelCase 既有往返、camel 优先与无元数据媒体不误合成。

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

// r392taDecode 解码 gemini 请求体。
func r392taDecode(t *testing.T, body string) *ir.Request {
	t.Helper()
	ic, ok := codec.Inbound("gemini")
	if !ok {
		t.Fatal("gemini inbound not registered")
	}
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("gemini decode: %v", err)
	}
	return req
}

// r392taGeminiParts 同族回编并取首条 content 的 parts 与注记。
func r392taGeminiParts(t *testing.T, req *ir.Request) ([]map[string]any, []string) {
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
	return w.Contents[0].Parts, notes
}

// r392taVideoMeta 取 part 上的 videoMetadata 子对象（缺席返回 nil）。
func r392taVideoMeta(p map[string]any) map[string]any {
	vm, _ := p["videoMetadata"].(map[string]any)
	return vm
}

// 核心 1：官方 SDK 线上形态（外 camel videoMetadata + 内 snake start_offset/end_offset）
// 同族往返必须保全裁剪区间，不能只剩 fps。
func TestR392TAVideoMetadataInnerSnakeRoundTrip(t *testing.T) {
	req := r392taDecode(t, `{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[`+
		`{"inlineData":{"data":"QUFBQQ==","mime_type":"video/mp4"},"videoMetadata":{"end_offset":"10s","fps":2.0,"start_offset":"5s"}}`+
		`]}]}`)
	parts, _ := r392taGeminiParts(t, req)
	if len(parts) != 1 {
		t.Fatalf("want 1 part, got %d", len(parts))
	}
	vm := r392taVideoMeta(parts[0])
	if vm == nil {
		t.Fatalf("videoMetadata dropped entirely: %v", parts[0])
	}
	if vm["startOffset"] != "5s" {
		t.Errorf("start_offset lost on roundtrip: videoMetadata=%v (want startOffset=5s)", vm)
	}
	if vm["endOffset"] != "10s" {
		t.Errorf("end_offset lost on roundtrip: videoMetadata=%v (want endOffset=10s)", vm)
	}
	if fps, _ := vm["fps"].(float64); fps != 2 {
		t.Errorf("fps = %v, want 2", vm["fps"])
	}
}

// 核心 2：顶层蛇形 video_metadata 落在带媒体内容的 part 上，同族往返保全整段元数据。
func TestR392TAVideoMetadataTopLevelSnakeRoundTrip(t *testing.T) {
	req := r392taDecode(t, `{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[`+
		`{"inline_data":{"mime_type":"video/mp4","data":"QUFBQQ=="},"video_metadata":{"fps":2.0,"start_offset":"5s","end_offset":"10s"}}`+
		`]}]}`)
	parts, _ := r392taGeminiParts(t, req)
	if len(parts) != 1 {
		t.Fatalf("want 1 part, got %d", len(parts))
	}
	vm := r392taVideoMeta(parts[0])
	if vm == nil {
		t.Fatalf("top-level video_metadata silently dropped: %v", parts[0])
	}
	if vm["startOffset"] != "5s" || vm["endOffset"] != "10s" {
		t.Errorf("video_metadata offsets lost: %v", vm)
	}
}

// 核心 3：顶层蛇形 video_metadata 跨族（chat_completions）丢弃必须报注记，不静默。
func TestR392TAVideoMetadataSnakeCrossFamilyNoted(t *testing.T) {
	req := r392taDecode(t, `{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[`+
		`{"inline_data":{"mime_type":"video/mp4","data":"QUFBQQ=="},"video_metadata":{"fps":2.0,"start_offset":"5s"}}`+
		`]}]}`)
	oc, ok := codec.Outbound("chat_completions")
	if !ok {
		t.Fatal("chat_completions outbound not registered")
	}
	_, notes, err := oc.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("chat encode: %v", err)
	}
	found := false
	for _, n := range notes {
		if strings.Contains(n, "videoMetadata/mediaResolution") {
			found = true
		}
	}
	if !found {
		t.Fatalf("cross-family loss of snake video_metadata not reported: %v", notes)
	}
}

// 对照 1：camelCase 内层键既有往返不受影响（r224 同口径）。
func TestR392TAVideoMetadataCamelStillRoundTrips(t *testing.T) {
	req := r392taDecode(t, `{"model":"m","contents":[{"role":"user","parts":[`+
		`{"inlineData":{"mimeType":"video/mp4","data":"AAAA"},"videoMetadata":{"fps":2,"startOffset":"5s","endOffset":"10.5s"}}`+
		`]}]}`)
	parts, _ := r392taGeminiParts(t, req)
	vm := r392taVideoMeta(parts[0])
	if vm == nil || vm["startOffset"] != "5s" || vm["endOffset"] != "10.5s" {
		t.Fatalf("camelCase videoMetadata roundtrip regressed: %v", parts[0])
	}
}

// 对照 2：camelCase 与 snake_case 内层键并存时 camelCase 优先。
func TestR392TAVideoMetadataCamelPreferredOverSnake(t *testing.T) {
	req := r392taDecode(t, `{"model":"m","contents":[{"role":"user","parts":[`+
		`{"inlineData":{"mimeType":"video/mp4","data":"AAAA"},"videoMetadata":{"startOffset":"1s","start_offset":"9s","endOffset":"2s","end_offset":"8s"}}`+
		`]}]}`)
	parts, _ := r392taGeminiParts(t, req)
	vm := r392taVideoMeta(parts[0])
	if vm == nil || vm["startOffset"] != "1s" || vm["endOffset"] != "2s" {
		t.Fatalf("camelCase should win over snake: %v", parts[0])
	}
}

// 对照 3：无元数据的普通媒体 part 往返不合成 videoMetadata，也无多余注记。
func TestR392TAPlainMediaNoVideoMetadataSynthesized(t *testing.T) {
	req := r392taDecode(t, `{"model":"m","contents":[{"role":"user","parts":[`+
		`{"inlineData":{"mimeType":"video/mp4","data":"AAAA"}}`+
		`]}]}`)
	parts, notes := r392taGeminiParts(t, req)
	if _, ok := parts[0]["videoMetadata"]; ok {
		t.Fatalf("plain media part synthesized videoMetadata: %v", parts[0])
	}
	for _, n := range notes {
		if strings.Contains(n, "videoMetadata") {
			t.Fatalf("plain media part got videoMetadata note: %v", notes)
		}
	}
}
