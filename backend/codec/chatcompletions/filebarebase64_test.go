package chatcompletions

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

const r186BareB64 = "JVBERi0xLjcKJXRlc3QgcGRmIGJvZHkK" // %PDF-1.7\n%test pdf body\n

func r186DecodeFilePart(t *testing.T, part string) ir.Block {
	t.Helper()
	ic, ok := codec.Inbound("chat_completions")
	if !ok {
		t.Fatal("chat_completions inbound missing")
	}
	ireq, err := ic.DecodeRequest([]byte(`{"model":"gpt-4o","messages":[{"role":"user","content":[` + part + `]}]}`))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	for _, m := range ireq.Messages {
		for _, b := range m.Content {
			if b.Media != nil {
				return b
			}
		}
	}
	t.Fatalf("no media block decoded")
	return ir.Block{}
}

func TestPartFileBareBase64DecodesIntoData(t *testing.T) {
	b := r186DecodeFilePart(t, `{"type":"file","file":{"filename":"a.pdf","file_data":"`+r186BareB64+`"}}`)
	if b.Type != ir.BlockDocument || b.Media == nil {
		t.Fatalf("block type=%v media=%+v", b.Type, b.Media)
	}
	if b.Media.URL != "" {
		t.Errorf("URL should be empty, got %q", b.Media.URL)
	}
	if b.Media.Data == "" {
		t.Fatalf("Media.Data is empty: %+v", b.Media)
	}
	raw, err := base64.StdEncoding.DecodeString(b.Media.Data)
	if err != nil || !strings.HasPrefix(string(raw), "%PDF-") {
		t.Errorf("decoded data not original PDF bytes: raw=%q err=%v", raw, err)
	}
	if mt := codec.SniffMediaType(b.Media); mt != "application/pdf" {
		t.Errorf("SniffMediaType=%q want application/pdf", mt)
	}

	// No filename: magic %PDF still yields application/pdf document.
	b2 := r186DecodeFilePart(t, `{"type":"file","file":{"file_data":"`+r186BareB64+`"}}`)
	if b2.Type != ir.BlockDocument || b2.Media == nil || b2.Media.Data == "" {
		t.Errorf("filename-less bare base64 not document data: type=%v media=%+v", b2.Type, b2.Media)
	}
}

func TestPartFileBareBase64CrossEncodesToNativeTargets(t *testing.T) {
	ic, _ := codec.Inbound("chat_completions")
	ireq, err := ic.DecodeRequest([]byte(`{"model":"gpt-4o","messages":[{"role":"user","content":[{"type":"file","file":{"filename":"a.pdf","file_data":"` + r186BareB64 + `"}}]}]}`))
	if err != nil {
		t.Fatal(err)
	}

	ao, _ := codec.Outbound("anthropic")
	abody, anotes, err := ao.(codec.LossyEncoder).EncodeRequestLossy(ireq)
	if err != nil {
		t.Fatal(err)
	}
	var am map[string]any
	json.Unmarshal(abody, &am)
	foundB64 := false
	for _, m := range am["messages"].([]any) {
		for _, br := range m.(map[string]any)["content"].([]any) {
			bm := br.(map[string]any)
			if bm["type"] == "document" {
				src := bm["source"].(map[string]any)
				if src["type"] == "base64" && src["media_type"] == "application/pdf" {
					foundB64 = true
				}
			}
		}
	}
	if !foundB64 {
		t.Errorf("anthropic not base64 source: %s notes=%v", abody, anotes)
	}

	goOut, _ := codec.Outbound("gemini")
	gbody, _, err := goOut.(codec.LossyEncoder).EncodeRequestLossy(ireq)
	if err != nil {
		t.Fatal(err)
	}
	var gm map[string]any
	json.Unmarshal(gbody, &gm)
	foundInline := false
	for _, c := range gm["contents"].([]any) {
		for _, pr := range c.(map[string]any)["parts"].([]any) {
			pm := pr.(map[string]any)
			if _, ok := pm["fileData"]; ok {
				t.Errorf("gemini got fileData instead of inlineData: %s", gbody)
			}
			if id, ok := pm["inlineData"].(map[string]any); ok && id["mimeType"] == "application/pdf" {
				foundInline = true
			}
		}
	}
	if !foundInline {
		t.Errorf("gemini lacks inlineData application/pdf: %s", gbody)
	}
}

func TestPartFileDataURIStructureAndNonBase64Unchanged(t *testing.T) {
	b1 := r186DecodeFilePart(t, `{"type":"file","file":{"filename":"a.pdf","file_data":"data:application/pdf;base64,`+r186BareB64+`"}}`)
	if b1.Media.Data != r186BareB64 || b1.Media.MediaType != "application/pdf" || b1.Media.URL != "" {
		t.Errorf("data URI branch changed: %+v", b1.Media)
	}
	b2 := r186DecodeFilePart(t, `{"type":"file","file":{"filename":"a.pdf","file_data":"https://example.com/a.pdf"}}`)
	if b2.Media.URL != "https://example.com/a.pdf" || b2.Media.Data != "" {
		t.Errorf("http url branch changed: %+v", b2.Media)
	}
	b3 := r186DecodeFilePart(t, `{"type":"file","file":{"filename":"a.pdf","file_id":"file_1"}}`)
	if b3.Media.FileID != "file_1" || b3.Media.Data != "" {
		t.Errorf("file_id branch changed: %+v", b3.Media)
	}
	b4 := r186DecodeFilePart(t, `{"type":"file","file":{"filename":"a.pdf","file_data":"not a url or base64 !!!"}}`)
	if b4.Media.URL != "not a url or base64 !!!" || b4.Media.Data != "" {
		t.Errorf("non-base64 fallback changed: %+v", b4.Media)
	}
}
