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

func r275wbGeminiFileData(t *testing.T, mime, uri string) *ir.Request {
	t.Helper()
	in, ok := codec.Inbound(codec.ProtocolGemini)
	if !ok {
		t.Fatal("gemini inbound not registered")
	}
	body := `{"contents":[{"role":"user","parts":[{"fileData":{"mimeType":"` + mime + `","fileUri":"` + uri + `"}},{"text":"please inspect the attachment"}]}]}`
	req, err := in.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("decode gemini request: %v", err)
	}
	return req
}

func r275wbEncodeAnthropic(t *testing.T, req *ir.Request) ([]byte, []string) {
	t.Helper()
	out, ok := codec.Outbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("anthropic outbound not registered")
	}
	clone := req.Clone()
	clone.Model = "claude-sonnet-4-5"
	le, ok := out.(codec.LossyEncoder)
	if !ok {
		t.Fatal("anthropic outbound not LossyEncoder")
	}
	b, notes, err := le.EncodeRequestLossy(clone)
	if err != nil {
		t.Fatalf("anthropic EncodeRequestLossy err: %v", err)
	}
	b2, err := out.EncodeRequest(clone)
	if err != nil {
		t.Fatalf("anthropic EncodeRequest err: %v", err)
	}
	if string(b) != string(b2) {
		t.Errorf("anthropic lossy and non-lossy request bytes differ:\n%s\n%s", b, b2)
	}
	return b, notes
}

type r275wbSource struct {
	Type      string `json:"type"`
	URL       string `json:"url"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

type r275wbBlock struct {
	Type   string        `json:"type"`
	Text   string        `json:"text"`
	Source *r275wbSource `json:"source"`
}

func r275wbUserBlocks(t *testing.T, b []byte) []r275wbBlock {
	t.Helper()
	var wire struct {
		Messages []struct {
			Role    string        `json:"role"`
			Content []r275wbBlock `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(b, &wire); err != nil {
		t.Fatalf("unmarshal anthropic body: %v", err)
	}
	var out []r275wbBlock
	for _, m := range wire.Messages {
		if m.Role == "user" {
			out = append(out, m.Content...)
		}
	}
	return out
}

func r275wbHasGSURLSource(blocks []r275wbBlock) bool {
	for _, blk := range blocks {
		if blk.Source != nil && blk.Source.Type == "url" && strings.HasPrefix(blk.Source.URL, "gs://") {
			return true
		}
	}
	return false
}

func r275wbHasPlaceholderText(blocks []r275wbBlock, wantSub string) bool {
	for _, blk := range blocks {
		if blk.Type == "text" && strings.Contains(blk.Text, wantSub) && strings.Contains(blk.Text, "gs://") {
			return true
		}
	}
	return false
}

func TestR275WBGeminiGCSFileURIToAnthropicDocument(t *testing.T) {
	req := r275wbGeminiFileData(t, "application/pdf", "gs://my-bucket/reports/q3-plan.pdf")
	b, notes := r275wbEncodeAnthropic(t, req)
	blocks := r275wbUserBlocks(t, b)
	if r275wbHasGSURLSource(blocks) {
		t.Errorf("anthropic document emitted unfetchable gs:// url source: %s", b)
	}
	if !r275wbHasPlaceholderText(blocks, "q3-plan.pdf") {
		t.Errorf("expected downgraded text placeholder carrying PDF reference, got %s", b)
	}
	joined := strings.Join(notes, "\n")
	if !strings.Contains(joined, "non-HTTP(S) URL") {
		t.Errorf("expected non-HTTP(S) URL downgrade loss note, got notes=%q", notes)
	}
}

func TestR275WBGeminiGCSImageToAnthropicImage(t *testing.T) {
	req := r275wbGeminiFileData(t, "image/png", "gs://my-bucket/photos/cat.png")
	b, notes := r275wbEncodeAnthropic(t, req)
	blocks := r275wbUserBlocks(t, b)
	if r275wbHasGSURLSource(blocks) {
		t.Errorf("anthropic image emitted unfetchable gs:// url source: %s", b)
	}
	if !r275wbHasPlaceholderText(blocks, "cat.png") {
		t.Errorf("expected downgraded text placeholder for image, got %s", b)
	}
	if !strings.Contains(strings.Join(notes, "\n"), "non-HTTP(S) URL") {
		t.Errorf("expected non-HTTP(S) URL downgrade loss note, got notes=%q", notes)
	}
}

func TestR275WBAnthropicGCSImageWithInlineBase64UsesBase64(t *testing.T) {
	req := &ir.Request{
		Model: "claude-sonnet-4-5",
		Messages: []ir.Message{{
			Role: ir.RoleUser,
			Content: []ir.Block{
				{Type: ir.BlockImage, Media: &ir.Media{
					MediaType: "image/png",
					URL:       "gs://my-bucket/photos/cat.png",
					Data:      "aGVsbG8=",
				}},
				{Type: ir.BlockText, Text: "describe"},
			},
		}},
	}
	b, _ := r275wbEncodeAnthropic(t, req)
	blocks := r275wbUserBlocks(t, b)
	foundB64 := false
	for _, blk := range blocks {
		if blk.Type == "image" && blk.Source != nil {
			if blk.Source.Type == "base64" && blk.Source.MediaType == "image/png" && blk.Source.Data == "aGVsbG8=" {
				foundB64 = true
			} else {
				t.Errorf("unexpected image source: %+v", *blk.Source)
			}
		}
	}
	if !foundB64 {
		t.Errorf("expected inline base64 source when Data present despite gs:// URL, got %s", b)
	}
}

func TestR275WBAnthropicHTTPSURLSourceControl(t *testing.T) {
	for _, tc := range []struct{ mime, uri, container string }{
		{"application/pdf", "https://example.com/reports/q3-plan.pdf", "document"},
		{"image/png", "https://example.com/photos/cat.png", "image"},
	} {
		req := r275wbGeminiFileData(t, tc.mime, tc.uri)
		b, notes := r275wbEncodeAnthropic(t, req)
		var wire struct {
			Messages []struct {
				Content []r275wbBlock `json:"content"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(b, &wire); err != nil {
			t.Fatalf("unmarshal anthropic body: %v", err)
		}
		found := false
		for _, m := range wire.Messages {
			for _, blk := range m.Content {
				if blk.Type == tc.container && blk.Source != nil && blk.Source.Type == "url" {
					if blk.Source.URL != tc.uri {
						t.Errorf("url mismatch: got %q want %q", blk.Source.URL, tc.uri)
					}
					found = true
				}
			}
		}
		if !found {
			t.Errorf("expected %s url source for %s, got %s", tc.container, tc.uri, b)
		}
		if strings.Contains(strings.Join(notes, "\n"), "non-HTTP(S) URL") {
			t.Errorf("unexpected non-HTTP(S) note for https url: %v", notes)
		}
	}
}

func TestR275WBGeminiNativeGCSURIControl(t *testing.T) {
	req := r275wbGeminiFileData(t, "application/pdf", "gs://my-bucket/reports/q3-plan.pdf")
	out, ok := codec.Outbound(codec.ProtocolGemini)
	if !ok {
		t.Fatal("gemini outbound not registered")
	}
	req.Model = "gemini-2.5-pro"
	le := out.(codec.LossyEncoder)
	b, notes, err := le.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("gemini EncodeRequestLossy err: %v", err)
	}
	if !strings.Contains(string(b), `"fileUri":"gs://my-bucket/reports/q3-plan.pdf"`) {
		t.Errorf("gemini native gs:// fileData must pass through verbatim: %s", b)
	}
	if len(notes) != 0 {
		t.Errorf("expected zero notes for gemini native gs:// fileData, got %v", notes)
	}
}
