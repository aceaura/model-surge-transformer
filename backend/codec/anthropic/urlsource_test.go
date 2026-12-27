package anthropic

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// 官方 URLImageSourceParam / URLPDFSourceParam 只有 type 与 url（extra=forbid 下
// media_type/data 会被拒）。URL 载体优先时也不得残留 media_type 或 base64 data。
func TestRequestURLMediaSourceOmitsBase64OnlyKeys(t *testing.T) {
	req := &ir.Request{
		Model:     "claude-sonnet-4-5",
		MaxTokens: 1024,
		Messages: []ir.Message{{
			Role: ir.RoleUser,
			Content: []ir.Block{
				{Type: ir.BlockImage, Media: &ir.Media{MediaType: "image/png", URL: "https://example.com/a.png"}},
				{Type: ir.BlockDocument, Media: &ir.Media{MediaType: "application/pdf", URL: "https://example.com/a.pdf"}},
				{Type: ir.BlockImage, Media: &ir.Media{MediaType: "image/png", URL: "https://example.com/b.png", Data: "QUJD"}},
			},
		}},
	}
	for _, enc := range []func(*ir.Request) ([]byte, error){
		EncodeRequest,
		func(r *ir.Request) ([]byte, error) {
			b, _, err := (outboundCodec{}).EncodeRequestLossy(r)
			return b, err
		},
	} {
		body, err := enc(req)
		if err != nil {
			t.Fatalf("encode: %v", err)
		}
		var w struct {
			Messages []struct {
				Content []map[string]any `json:"content"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(body, &w); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(w.Messages) != 1 {
			t.Fatalf("unexpected message blocks: %s", body)
		}
		var blocks []map[string]any
		for _, b := range w.Messages[0].Content {
			if _, hasSrc := b["source"]; hasSrc {
				blocks = append(blocks, b)
			}
		}
		if len(blocks) != 3 {
			t.Fatalf("expected 3 media source blocks, got %s", body)
		}
		wantURLs := []string{"https://example.com/a.png", "https://example.com/a.pdf", "https://example.com/b.png"}
		for i, wantURL := range wantURLs {
			src, ok := blocks[i]["source"].(map[string]any)
			if !ok {
				t.Fatalf("block %d missing source: %s", i, body)
			}
			if src["type"] != "url" || src["url"] != wantURL {
				t.Fatalf("block %d source mismatch: %v", i, src)
			}
			if len(src) != 2 {
				t.Fatalf("block %d url source must only have type and url, got %v", i, src)
			}
			for _, forbidden := range []string{"media_type", "data", "file_id"} {
				if _, exists := src[forbidden]; exists {
					t.Fatalf("block %d url source leaked %s: %v", i, forbidden, src)
				}
			}
		}
	}
}

// base64 载体仍是 base64/media_type/data 三键且不带 url。
func TestRequestBase64MediaSourceKeepsRequiredKeys(t *testing.T) {
	req := &ir.Request{
		Model:     "claude-sonnet-4-5",
		MaxTokens: 1024,
		Messages: []ir.Message{{
			Role: ir.RoleUser,
			Content: []ir.Block{
				{Type: ir.BlockImage, Media: &ir.Media{MediaType: "image/png", Data: "QUJD"}},
			},
		}},
	}
	body, err := EncodeRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	var w struct {
		Messages []struct {
			Content []map[string]any `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &w); err != nil {
		t.Fatal(err)
	}
	var src map[string]any
	for _, b := range w.Messages[0].Content {
		if s, ok := b["source"].(map[string]any); ok {
			src = s
			break
		}
	}
	if src["type"] != "base64" || src["media_type"] != "image/png" || src["data"] != "QUJD" || len(src) != 3 {
		t.Fatalf("unexpected base64 source: %v", src)
	}
}
