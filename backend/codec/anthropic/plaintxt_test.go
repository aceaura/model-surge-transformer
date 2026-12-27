package anthropic

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
)

func TestPlainTextDocumentSourceDecodedAsBase64Media(t *testing.T) {
	rawText := "The grass is green. The sky is blue."
	body := `{"model":"claude-sonnet-4-5","max_tokens":1024,"messages":[{"role":"user","content":[` +
		`{"type":"document","source":{"type":"text","media_type":"text/plain","data":"The grass is green. The sky is blue."}},` +
		`{"type":"text","text":"color?"}]}]}`
	req, err := DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	var foundMedia bool
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.Media != nil {
				foundMedia = true
				if b.Media.MediaType != "text/plain" {
					t.Fatalf("MediaType = %q, want text/plain", b.Media.MediaType)
				}
				got, err := base64.StdEncoding.DecodeString(b.Media.Data)
				if err != nil || string(got) != rawText {
					t.Fatalf("Media.Data not base64 of raw text: %q err=%v", b.Media.Data, err)
				}
			}
		}
	}
	if !foundMedia {
		t.Fatal("no media block decoded from plain text document")
	}

	// Chat 与 Responses 出站的 file_data 必须是合法可解的 base64 data URI。
	for _, dst := range []string{"chat_completions", "responses"} {
		oc, ok := codec.Outbound(dst)
		if !ok {
			t.Fatalf("outbound %s missing", dst)
		}
		encoded, err := oc.EncodeRequest(req.Clone())
		if err != nil {
			t.Fatalf("%s EncodeRequest: %v", dst, err)
		}
		var parsed any
		if err := json.Unmarshal(encoded, &parsed); err != nil {
			t.Fatal(err)
		}
		var checkPart func(v any)
		sawFileData := false
		checkPart = func(v any) {
			switch x := v.(type) {
			case map[string]any:
				if fd, ok := x["file_data"].(string); ok {
					sawFileData = true
					parts := strings.SplitN(fd, ",", 2)
					if len(parts) != 2 || parts[0] != "data:text/plain;base64" {
						t.Fatalf("%s bad file_data prefix: %q", dst, fd)
					}
					dec, err := base64.StdEncoding.DecodeString(parts[1])
					if err != nil || string(dec) != rawText {
						t.Fatalf("%s file_data payload invalid base64 or wrong text: %q err=%v", dst, parts[1], err)
					}
				}
				for _, val := range x {
					checkPart(val)
				}
			case []any:
				for _, val := range x {
					checkPart(val)
				}
			}
		}
		checkPart(parsed)
		if !sawFileData {
			t.Fatalf("%s output missing file_data: %s", dst, encoded)
		}
	}
}
