// Placement: backend/codec/responses/r317tc_input_image_carrier_test.go
// Package: responses (internal test package, same as imagefidelity_test.go;
// uses DecodeRequest + outboundCodec{}.EncodeRequest)
//
// Lane C (W21): input_image 的 image_url 与 file_id 官方互斥——两者都不传上游回
// 400（input_image must have image_url or file_id），两者都传也回 400
// （input_image cannot have both image_url and file_id；DeepSeek Responses 文档
// 镜像 OpenAI 规范，openai SDK ResponseInputImageParam 两键皆 Optional[str]）。
// 此前解码无条件 media.FileID = p.FileID，把两种载体同时留在 IR；encodeImagePart
// 的 URL/Data 分支又原样附带 FileID，同族往返就吐回双载体→上游 400。修复后与
// input_file 的 file_data>file_url>file_id 同一口径：有 image_url 载荷（URL 或
// data URI）时以它为准、file_id 仅兜底；编码 URL/Data 分支不再附带 file_id。
// 以下钉住解码优先级、编码不吐双载体、往返干净，以及 file_id-only / url-only 控制组。
package responses

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// r317tcImagePart 从 responses 出站 body 里取第一个 input_image 部件 map。
func r317tcImagePart(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("unmarshal responses body: %v", err)
	}
	items, ok := m["input"].([]any)
	if !ok {
		t.Fatalf("responses input 不是 item 数组: %+v", m["input"])
	}
	for _, it := range items {
		im, ok := it.(map[string]any)
		if !ok || im["type"] != "message" {
			continue
		}
		parts, _ := im["content"].([]any)
		for _, p := range parts {
			pm, ok := p.(map[string]any)
			if ok && pm["type"] == "input_image" {
				return pm
			}
		}
	}
	t.Fatalf("出站 body 里没有 input_image 部件: %s", body)
	return nil
}

func r317tcEncode(t *testing.T, req *ir.Request) []byte {
	t.Helper()
	body, err := outboundCodec{}.EncodeRequest(req)
	if err != nil {
		t.Fatalf("EncodeRequest: %v", err)
	}
	return body
}

// 核心：image_url(url) 与 file_id 同时给→解码以 image_url 为准，FileID 清空。
func TestR317TCInputImageDualCarrierDecodePrecedence(t *testing.T) {
	body := []byte(`{"model":"m","input":[{"type":"message","role":"user","content":[` +
		`{"type":"input_image","image_url":{"url":"https://example.com/a.png"},"file_id":"file-img-9","detail":"high"}]}]}`)
	req, err := DecodeRequest(body)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	media := req.Messages[0].Content[0].Media
	if media == nil || media.URL != "https://example.com/a.png" {
		t.Fatalf("image_url 应胜出: %+v", media)
	}
	if media.FileID != "" {
		t.Errorf("image_url 与 file_id 互斥，有 image_url 时 FileID 应清空，got %q", media.FileID)
	}
}

// 核心：image_url(data URI) 与 file_id 同时给→解码以 data 载荷为准，FileID 清空。
func TestR317TCInputImageDualCarrierDataURI(t *testing.T) {
	body := []byte(`{"model":"m","input":[{"type":"message","role":"user","content":[` +
		`{"type":"input_image","image_url":{"url":"data:image/png;base64,AAAA"},"file_id":"file-img-9"}]}]}`)
	req, err := DecodeRequest(body)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	media := req.Messages[0].Content[0].Media
	if media == nil || media.Data == "" {
		t.Fatalf("data URI 应解出 base64 载荷: %+v", media)
	}
	if media.FileID != "" {
		t.Errorf("有 data 载荷时 FileID 应清空，got %q", media.FileID)
	}
}

// 核心：IR 图片同时带 URL 与 FileID→编码只吐 image_url，不附带 file_id（避免上游 400）。
func TestR317TCInputImageDualCarrierEncodeNoBoth(t *testing.T) {
	req := &ir.Request{
		Model: "m",
		Messages: []ir.Message{{
			Role: ir.RoleUser,
			Content: []ir.Block{{Type: ir.BlockImage, Media: &ir.Media{
				URL: "https://example.com/a.png", FileID: "file-img-9", Detail: "high",
			}}},
		}},
	}
	pm := r317tcImagePart(t, r317tcEncode(t, req))
	if _, ok := pm["image_url"]; !ok {
		t.Fatalf("应保留 image_url: %+v", pm)
	}
	if _, ok := pm["file_id"]; ok {
		t.Errorf("image_url 与 file_id 互斥，编码不应同时吐 file_id: %+v", pm)
	}
}

// 核心：双载体 input_image 同族往返→出站只剩 image_url，无 file_id（不再 400）。
func TestR317TCInputImageRoundTripDualCarrier(t *testing.T) {
	body := []byte(`{"model":"m","input":[{"type":"message","role":"user","content":[` +
		`{"type":"input_image","image_url":{"url":"https://example.com/a.png"},"file_id":"file-img-9"}]}]}`)
	req, err := DecodeRequest(body)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	pm := r317tcImagePart(t, r317tcEncode(t, req))
	if _, ok := pm["file_id"]; ok {
		t.Errorf("往返后不应残留 file_id（上游会 400）: %+v", pm)
	}
	if _, ok := pm["image_url"]; !ok {
		t.Errorf("往返后应保留 image_url: %+v", pm)
	}
}

// 控制组：file_id-only 仍正常往返（锁定行为不受影响）。
func TestR317TCInputImageFileIDOnlyControl(t *testing.T) {
	body := []byte(`{"model":"m","input":[{"type":"message","role":"user","content":[` +
		`{"type":"input_image","file_id":"file-img-1","detail":"high"}]}]}`)
	req, err := DecodeRequest(body)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	media := req.Messages[0].Content[0].Media
	if media == nil || media.FileID != "file-img-1" || media.URL != "" || media.Data != "" {
		t.Fatalf("file_id-only 解码不对: %+v", media)
	}
	pm := r317tcImagePart(t, r317tcEncode(t, req))
	if pm["file_id"] != "file-img-1" {
		t.Errorf("file_id-only 应原样带回: %+v", pm)
	}
	if _, ok := pm["image_url"]; ok {
		t.Errorf("file_id-only 不应凭空造 image_url: %+v", pm)
	}
}

// 控制组：image_url-only 仍正常往返，不附带 file_id。
func TestR317TCInputImageURLOnlyControl(t *testing.T) {
	body := []byte(`{"model":"m","input":[{"type":"message","role":"user","content":[` +
		`{"type":"input_image","image_url":{"url":"https://example.com/a.png","detail":"low"}}]}]}`)
	req, err := DecodeRequest(body)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	media := req.Messages[0].Content[0].Media
	if media == nil || media.URL != "https://example.com/a.png" || media.FileID != "" {
		t.Fatalf("image_url-only 解码不对: %+v", media)
	}
	pm := r317tcImagePart(t, r317tcEncode(t, req))
	if _, ok := pm["file_id"]; ok {
		t.Errorf("image_url-only 不应有 file_id: %+v", pm)
	}
	if !strings.Contains(string(r317tcEncode(t, req)), "https://example.com/a.png") {
		t.Errorf("image_url-only 应保留 url")
	}
}
