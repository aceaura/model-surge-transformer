package gemini

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestGeminiInlineDataDataURIPrefixStripped(t *testing.T) {
	cases := []struct {
		name, mime, data, wantMIME string
	}{
		{"plain header", "image/png", "data:image/png;base64,iVBORw0KGgowMTIzNDU2Nzg5YWJjZGVm", "image/png"},
		{"params and upper base64", "", "data:image/png;charset=utf-8;BASE64,iVBORw0KGgowMTIzNDU2Nzg5YWJjZGVm", "image/png"},
		{"explicit mime wins when present", "image/png", "data:image/png;base64,iVBORw0KGg\r\nwMTIzNDU2Nzg5YWJjZGVm", "image/png"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			blobMap := map[string]string{"data": tc.data}
			if tc.mime != "" {
				blobMap["mimeType"] = tc.mime
			}
			blobJSON, _ := json.Marshal(blobMap)
			req, err := DecodeRequest([]byte(`{"contents":[{"role":"user","parts":[{"inlineData":` + string(blobJSON) + `}]}]}`))
			if err != nil {
				t.Fatalf("DecodeRequest: %v", err)
			}
			b := req.Messages[0].Content[0]
			if b.Type != ir.BlockImage || b.Media == nil {
				t.Fatalf("block not image: %+v", b)
			}
			if b.Media.URL != "" || strings.Contains(b.Media.Data, "data:") || strings.ContainsAny(b.Media.Data, " \r\n\t") {
				t.Errorf("unclean inline media: %+v", b.Media)
			}
			if b.Media.MediaType != tc.wantMIME {
				t.Errorf("MediaType=%q want %q", b.Media.MediaType, tc.wantMIME)
			}
			if _, err := base64.StdEncoding.DecodeString(b.Media.Data); err != nil {
				t.Errorf("Data not std base64: %v", err)
			}
		})
	}
}

func TestGeminiFileDataDataURIMovedToInlineData(t *testing.T) {
	req, err := DecodeRequest([]byte(`{"contents":[{"role":"user","parts":[{"text":"summarize"},{"fileData":{"mimeType":"application/pdf","fileUri":"data:application/pdf;base64,JVBERi0xLjcKJXRlc3QgcGRmIGJvZHkK"}}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	var media *ir.Media
	for _, b := range req.Messages[0].Content {
		if b.Media != nil {
			media = b.Media
			if b.Type != ir.BlockDocument {
				t.Errorf("type=%q want document", b.Type)
			}
		}
	}
	if media == nil {
		t.Fatal("no media block")
	}
	if media.URL != "" || media.MediaType != "application/pdf" {
		t.Errorf("media URL/MediaType = %q/%q", media.URL, media.MediaType)
	}
	raw, err := base64.StdEncoding.DecodeString(media.Data)
	if err != nil || !strings.HasPrefix(string(raw), "%PDF-") {
		t.Errorf("Data not PDF: %q err=%v", raw, err)
	}

	ao, _ := codec.Outbound("anthropic")
	abody, anotes, err := ao.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range anotes {
		if strings.Contains(n, "dropped document") {
			t.Errorf("unexpected dropped document note: %s", n)
		}
	}
	var am map[string]any
	json.Unmarshal(abody, &am)
	foundB64Doc := false
	for _, m := range am["messages"].([]any) {
		c, _ := m.(map[string]any)["content"].([]any)
		for _, br := range c {
			bm := br.(map[string]any)
			if bm["type"] == "document" {
				src := bm["source"].(map[string]any)
				if src["type"] == "base64" {
					foundB64Doc = true
				}
			}
		}
	}
	if !foundB64Doc {
		t.Errorf("anthropic not base64 doc: %s", abody)
	}

	goOut, _ := codec.Outbound("gemini")
	gbody, _, err := goOut.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatal(err)
	}
	gs := string(gbody)
	if strings.Contains(gs, `"fileData"`) || !strings.Contains(gs, `"inlineData"`) {
		t.Errorf("gemini re-encode should be inlineData not fileData: %s", gbody)
	}
}

func TestGeminiFunctionResponseDataURICleaned(t *testing.T) {
	body := []byte(`{
	  "model": "gemini-3-pro",
	  "contents": [
	    {"role":"user","parts":[{"text":"take screenshot"}]},
	    {"role":"model","parts":[{"functionCall":{"id":"call_1","name":"screenshot","args":{}}}]},
	    {"role":"user","parts":[{"functionResponse":{"id":"call_1","name":"screenshot","response":{"output":"captured screen"},"parts":[
	      {"inlineData":{"mimeType":"image/png","data":"data:image/png;base64,iVBORw0KGgowMTIzNDU2Nzg5YWJjZGVm"}}
	    ]}}]}
	  ]
	}`)
	req, err := DecodeRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	foundClean := false
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.ToolResult != nil {
				for _, tb := range b.ToolResult.Content {
					if tb.Media != nil {
						if strings.Contains(tb.Media.Data, "data:") {
							t.Errorf("tool result media has data: prefix: %s", tb.Media.Data)
						}
						if _, err := base64.StdEncoding.DecodeString(tb.Media.Data); err == nil {
							foundClean = true
						}
					}
				}
			}
		}
	}
	if !foundClean {
		t.Fatal("no clean media found in tool result content")
	}
}

func TestGeminiMediaURIRegularURLsAndNonBase64Untouched(t *testing.T) {
	for _, u := range []string{"https://example.com/a.pdf", "gs://bucket/a.pdf"} {
		req, err := DecodeRequest([]byte(`{"contents":[{"role":"user","parts":[{"fileData":{"mimeType":"application/pdf","fileUri":"` + u + `","displayName":"a.pdf"}}]}]}`))
		if err != nil {
			t.Fatal(err)
		}
		m := req.Messages[0].Content[0].Media
		if m == nil || m.URL != u || m.Data != "" || m.Name != "a.pdf" {
			t.Errorf("regular URI changed: %+v", m)
		}
	}
	req, err := DecodeRequest([]byte(`{"contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"text/plain","data":"not@@base64"}}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	m := req.Messages[0].Content[0].Media
	if m == nil || m.Data != "not@@base64" {
		t.Errorf("non-base64 inline data altered: %+v", m)
	}
}
