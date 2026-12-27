package codec

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR184SniffCanonicalAliasesAndGenericFallback(t *testing.T) {
	pngB64 := "iVBORw0KGgowMTIzNDU2Nzg5YWJjZGVm"
	jpegB64 := "/9j/4AAQSkZJRgAAAAAAAA=="
	webpB64 := "UklGRiQAAABXRUJQVlA4" // RIFF....WEBP
	plainB64 := "cGxhaW4gdGV4dCBub3MgbWFnaWM="
	cases := []struct {
		name string
		m    *ir.Media
		want string
	}{
		{"jpg_alias", &ir.Media{MediaType: "image/jpg"}, "image/jpeg"},
		{"jpg_alias_params", &ir.Media{MediaType: "Image/JPG; charset=binary"}, "image/jpeg"},
		{"xpdf_alias", &ir.Media{MediaType: "application/x-pdf"}, "application/pdf"},
		{"octet_png_magic", &ir.Media{MediaType: "application/octet-stream", Data: pngB64}, "image/png"},
		{"octet_name_pdf", &ir.Media{MediaType: "application/octet-stream", Name: "a.pdf", Data: pngB64}, "application/pdf"},
		{"octet_url_pdf", &ir.Media{MediaType: "application/octet-stream", URL: "https://x/a.pdf?x=1"}, "application/pdf"},
		{"binary_octet_webp", &ir.Media{MediaType: "binary/octet-stream", Data: webpB64}, "image/webp"},
		{"octet_no_magic_fallback", &ir.Media{MediaType: "application/octet-stream", Data: plainB64}, "application/octet-stream"},
		{"explicit_wav_wins", &ir.Media{MediaType: "audio/wav", Name: "a.png", Data: pngB64}, "audio/wav"},
		{"empty_unknown", &ir.Media{Data: plainB64}, ""},
		{"explicit_jpeg_kept", &ir.Media{MediaType: "image/jpeg", Data: pngB64}, "image/jpeg"},
	}
	_ = jpegB64
	for _, tc := range cases {
		if got := SniffMediaType(tc.m); got != tc.want {
			t.Errorf("%s: SniffMediaType = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestR184SniffCanonicalEliminatesDowngradeAndNoteMismatch(t *testing.T) {
	// S4a: Anthropic image with image/jpg
	icA, _ := Inbound("anthropic")
	irA, err := icA.DecodeRequest([]byte(`{"model":"claude-sonnet-4-5","max_tokens":64,"messages":[{"role":"user","content":[{"type":"text","text":"describe"},{"type":"image","source":{"type":"base64","media_type":"image/jpg","data":"/9j/4AAQSkZJRgAAAAAAAA=="}}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	// S4c: Anthropic document application/x-pdf
	irPdf, err := icA.DecodeRequest([]byte(`{"model":"claude-sonnet-4-5","max_tokens":64,"messages":[{"role":"user","content":[{"type":"text","text":"summarize"},{"type":"document","source":{"type":"base64","media_type":"application/x-pdf","data":"JVBERi0xLjcKJXRlc3QgcGRmIGJvZHkK"},"title":"a.pdf"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	// S4b: generic octet-stream PNG bytes as image media
	irOct := &ir.Request{
		Model: "m",
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{
			{Type: ir.BlockImage, Media: &ir.Media{MediaType: "application/octet-stream", Name: "blob", Data: "iVBORw0KGgowMTIzNDU2Nzg5YWJjZGVm"}},
		}}},
	}

	for _, req := range []*ir.Request{irA, irOct, irPdf} {
		for _, p := range []string{"anthropic", "chat_completions", "responses", "gemini"} {
			oc, ok := Outbound(p)
			if !ok {
				t.Fatal("missing outbound", p)
			}
			body, notes, err := oc.(LossyEncoder).EncodeRequestLossy(req)
			if err != nil {
				t.Fatalf("%s: %v", p, err)
			}
			joined := strings.Join(notes, "\n")
			if strings.Contains(joined, "unsupported media type") || strings.Contains(joined, "downgraded to text") {
				t.Errorf("req %p -> %s: unexpected downgrade notes: %s", req, p, joined)
			}
			var m map[string]any
			json.Unmarshal(body, &m)
			switch p {
			case "anthropic":
				s := string(body)
				if !strings.Contains(s, `"type":"image"`) && !strings.Contains(s, `"type":"document"`) {
					t.Errorf("anthropic lost media block: %s", s)
				}
			case "chat_completions":
				if !strings.Contains(string(body), `"image_url"`) && !strings.Contains(string(body), `"type":"file"`) {
					t.Errorf("chat lost media block: %s", string(body))
				}
			case "responses":
				s := string(body)
				if !strings.Contains(s, `"input_image"`) && !strings.Contains(s, `"input_file"`) {
					t.Errorf("responses lost media: %s", s)
				}
			case "gemini":
				s := string(body)
				if !strings.Contains(s, `"inlineData"`) {
					t.Errorf("gemini lost inlineData: %s", s)
				}
			}
		}
	}
}
