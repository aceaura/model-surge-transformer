package anthropic

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

const r220uExtlessURLBody = `{"model":"claude-sonnet-4-5","max_tokens":1024,"messages":[{"role":"user","content":[` +
	`{"type":"image","source":{"type":"url","url":"https://cdn.example.com/signed/abc123?token=xyz"}},` +
	`{"type":"document","title":"Spec","source":{"type":"url","url":"https://cdn.example.com/files/def456"}}` +
	`]}]}`

func TestR223ExtensionlessURLImageAndDocumentRoundTrip(t *testing.T) {
	req, err := DecodeRequest([]byte(r220uExtlessURLBody))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	blocks := req.Messages[0].Content
	if len(blocks) != 2 {
		t.Fatalf("want 2 blocks, got %d", len(blocks))
	}
	if blocks[0].Type != ir.BlockImage {
		t.Errorf("block0 decoded type = %v, want BlockImage", blocks[0].Type)
	}
	if blocks[1].Type != ir.BlockDocument {
		t.Errorf("block1 decoded type = %v, want BlockDocument", blocks[1].Type)
	}
	if blocks[0].Media == nil || blocks[0].Media.MediaType != "" || blocks[1].Media == nil || blocks[1].Media.MediaType != "" {
		t.Errorf("URL source has no media_type; must not fabricate MediaType: %q %q", blocks[0].Media.MediaType, blocks[1].Media.MediaType)
	}

	wire, notes, err := outboundCodec{}.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy: %v", err)
	}
	if strings.Contains(strings.Join(notes, "\n"), "downgraded to text") {
		t.Errorf("delivered URL media falsely reported as downgraded to text: %v", notes)
	}
	var w struct {
		Messages []struct {
			Content []map[string]any `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(wire, &w); err != nil {
		t.Fatalf("unmarshal wire: %v", err)
	}
	outBlocks := w.Messages[0].Content
	if len(outBlocks) != 2 {
		t.Fatalf("want 2 outbound content blocks, got %d: %s", len(outBlocks), wire)
	}
	wantTypes := []string{"image", "document"}
	wantURLs := []string{"https://cdn.example.com/signed/abc123?token=xyz", "https://cdn.example.com/files/def456"}
	for i := 0; i < 2; i++ {
		if outBlocks[i]["type"] != wantTypes[i] {
			t.Errorf("out block %d type = %v, want %s (wire=%s)", i, outBlocks[i]["type"], wantTypes[i], wire)
		}
		src, _ := outBlocks[i]["source"].(map[string]any)
		if src == nil {
			t.Errorf("out block %d missing source: %v", i, outBlocks[i])
			continue
		}
		if len(src) != 2 || src["type"] != "url" || src["url"] != wantURLs[i] {
			t.Errorf("out block %d source = %v, want exactly {type:url, url:%s}", i, src, wantURLs[i])
		}
	}
	if outBlocks[1]["title"] != "Spec" {
		t.Errorf("document title lost on roundtrip: %v", outBlocks[1])
	}
}

// 正控 1：URL 路径带 .png 后缀时仍按嗅出的 image/png 分类（即使外层是 document 容器），既有口径不变。
func TestR223DocumentWithImageExtURLMimeWinsControl(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":1024,"messages":[{"role":"user","content":[{"type":"document","source":{"type":"url","url":"https://example.com/pic.png"}}]}]}`
	req, err := DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	if req.Messages[0].Content[0].Type != ir.BlockImage {
		t.Fatalf("URL .png inside document container should classify as BlockImage, got %v", req.Messages[0].Content[0].Type)
	}
	wire, err := EncodeRequest(req)
	if err != nil {
		t.Fatalf("EncodeRequest: %v", err)
	}
	if !strings.Contains(string(wire), `"type":"image"`) {
		t.Errorf("expected image block in roundtrip wire: %s", wire)
	}
}

// 正控 2：URL 后缀明确为音频（audio/mpeg）时不按容器名强行还原成图片/PDF，仍按既有口径降级文本并报表。
func TestR223Mp3ExtURLAudioStillDowngradedControl(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":1024,"messages":[{"role":"user","content":[{"type":"document","source":{"type":"url","url":"https://example.com/clip.mp3"}}]}]}`
	req, err := DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	if req.Messages[0].Content[0].Type != ir.BlockAudio {
		t.Fatalf("expected BlockAudio for .mp3 URL, got %v", req.Messages[0].Content[0].Type)
	}
	wire, notes, err := outboundCodec{}.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy: %v", err)
	}
	if !strings.Contains(string(wire), `"type":"text"`) || strings.Contains(string(wire), `"type":"audio"`) {
		t.Errorf("audio URL should still downgrade to text: %s", wire)
	}
	if !strings.Contains(strings.Join(notes, "\n"), "downgraded to text") {
		t.Errorf("audio downgrade must be noted: %v", notes)
	}
}

// 正控 3：带扩展名的 URL 图片（.png）同族往返保持两键 url source，不受 MediaType 嗅探影响。
func TestR223ExtNamedURLImageRoundTripControl(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":1024,"messages":[{"role":"user","content":[{"type":"image","source":{"type":"url","url":"https://example.com/a.png"}}]}]}`
	req, err := DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	if req.Messages[0].Content[0].Type != ir.BlockImage {
		t.Fatalf("expected BlockImage for .png URL, got %v", req.Messages[0].Content[0].Type)
	}
	wire, notes, err := outboundCodec{}.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy: %v", err)
	}
	if !strings.Contains(string(wire), `"type":"image"`) || !strings.Contains(string(wire), `"source":{"type":"url","url":"https://example.com/a.png"}`) {
		t.Errorf("unexpected .png URL image wire: %s", wire)
	}
	if len(notes) != 0 {
		t.Errorf("unexpected notes on clean .png URL image: %v", notes)
	}
}
