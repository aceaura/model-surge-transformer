package gemini

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR91GeminiInboundInlineDataSnakeCaseInnerFromOfficialSDK(t *testing.T) {
	// 官方 google-genai Python SDK v3.12.0 真实抓包形态：
	// 外层 inlineData camelCase，内层 mime_type snake_case。
	body := []byte(`{
	  "model": "gemini-2.5-flash",
	  "contents": [{"role":"user","parts":[
	    {"inlineData":{"data":"MTIz","mime_type":"image/png","display_name":"a.png"}},
	    {"fileData":{"file_uri":"https://example.com/a.pdf","mime_type":"application/pdf","display_name":"a.pdf"}}
	  ]}]
	}`)
	req, err := DecodeRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(req.Messages) != 1 || len(req.Messages[0].Content) != 2 {
		t.Fatalf("unexpected messages: %+v", req.Messages)
	}
	img := req.Messages[0].Content[0]
	if img.Type != ir.BlockImage || img.Media == nil ||
		img.Media.MediaType != "image/png" || img.Media.Data != "MTIz" || img.Media.Name != "a.png" {
		t.Fatalf("snake_case inlineData image misdecoded: %+v", img)
	}
	doc := req.Messages[0].Content[1]
	if doc.Type != ir.BlockDocument || doc.Media == nil ||
		doc.Media.MediaType != "application/pdf" ||
		doc.Media.URL != "https://example.com/a.pdf" || doc.Media.Name != "a.pdf" {
		t.Fatalf("snake_case fileData document misdecoded: %+v", doc)
	}
}

func TestR91GeminiInlineDataCamelCaseWinsWhenBothKeysPresent(t *testing.T) {
	req, err := DecodeRequest([]byte(`{
	  "contents": [{"role":"user","parts":[
	    {"inlineData":{"data":"AAAA","mimeType":"image/jpeg","mime_type":"text/plain"}},
	    {"fileData":{"fileUri":"https://example.com/camel.png","file_uri":"https://example.com/snake.png","mimeType":"image/png","mime_type":"text/plain"}}
	  ]}]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	c := req.Messages[0].Content
	if c[0].Type != ir.BlockImage || c[0].Media.MediaType != "image/jpeg" {
		t.Fatalf("camelCase mimeType should win: %+v", c[0])
	}
	if c[1].Media.URL != "https://example.com/camel.png" || c[1].Media.MediaType != "image/png" {
		t.Fatalf("camelCase fileUri/mimeType should win: %+v", c[1])
	}
}

func TestR91GeminiBlobAndFileDataMarshalStillCamelCase(t *testing.T) {
	blob, err := json.Marshal(wireBlob{MimeType: "image/png", Data: "MTIz", DisplayName: "a.png"})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(blob, []byte(`"mimeType":"image/png"`)) || !bytes.Contains(blob, []byte(`"displayName":"a.png"`)) ||
		bytes.Contains(blob, []byte("mime_type")) || bytes.Contains(blob, []byte("display_name")) {
		t.Fatalf("wireBlob outbound keys polluted: %s", blob)
	}
	fd, err := json.Marshal(wireFileData{MimeType: "application/pdf", FileURI: "https://example.com/a.pdf", DisplayName: "a.pdf"})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(fd, []byte(`"fileUri":"https://example.com/a.pdf"`)) ||
		!bytes.Contains(fd, []byte(`"mimeType":"application/pdf"`)) ||
		bytes.Contains(fd, []byte("file_uri")) || bytes.Contains(fd, []byte("mime_type")) {
		t.Fatalf("wireFileData outbound keys polluted: %s", fd)
	}
}
