package codec_test

import (
	"encoding/base64"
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

func r210EncodeMediaPart(t *testing.T, target string, b ir.Block) map[string]any {
	t.Helper()
	oc, ok := codec.Outbound(target)
	if !ok {
		t.Fatalf("outbound %q missing", target)
	}
	req := &ir.Request{
		Model:     "m",
		MaxTokens: 64,
		Messages: []ir.Message{{
			Role:    ir.RoleUser,
			Content: []ir.Block{{Type: ir.BlockText, Text: "summarize"}, b},
		}},
	}
	body, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("%s EncodeRequest: %v", target, err)
	}
	var parsed struct {
		Messages []struct {
			Content []map[string]any `json:"content"`
		} `json:"messages"`
		Input []struct {
			Content []map[string]any `json:"content"`
		} `json:"input"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		t.Fatalf("unmarshal %s body: %v (%s)", target, err, body)
	}
	parts := parsed.Messages
	if target == codec.ProtocolResponses {
		if len(parsed.Input) != 1 {
			t.Fatalf("responses input len=%d: %s", len(parsed.Input), body)
		}
		return findMediaWirePart(t, parsed.Input[0].Content)
	}
	if len(parts) != 1 {
		t.Fatalf("chat messages len=%d: %s", len(parts), body)
	}
	return findMediaWirePart(t, parts[0].Content)
}

func findMediaWirePart(t *testing.T, parts []map[string]any) map[string]any {
	t.Helper()
	for _, p := range parts {
		if p["type"] != "text" && p["type"] != "input_text" {
			return p
		}
	}
	t.Fatalf("no non-text part in %+v", parts)
	return nil
}

func TestR210InlinePDFWithoutNameSynthesizesFilename(t *testing.T) {
	pdfB64 := base64.StdEncoding.EncodeToString([]byte("%PDF-1.4\nhello\n%%EOF"))
	doc := ir.Block{Type: ir.BlockDocument, Media: &ir.Media{
		MediaType: "application/pdf",
		Data:      pdfB64,
	}}

	for _, tc := range []struct {
		target, partType, wireKey string
	}{
		{codec.ProtocolChatCompletions, "file", "file"},
		{codec.ProtocolResponses, "input_file", ""},
	} {
		p := r210EncodeMediaPart(t, tc.target, doc)
		if p["type"] != tc.partType {
			t.Fatalf("%s part type=%v want %s (%v)", tc.target, p["type"], tc.partType, p)
		}
		if tc.wireKey != "" {
			fobj, ok := p[tc.wireKey].(map[string]any)
			if !ok {
				t.Fatalf("%s missing %s object: %v", tc.target, tc.wireKey, p)
			}
			if got := fobj["filename"]; got != "document.pdf" {
				t.Errorf("%s file_data filename=%v want document.pdf (%v)", tc.target, got, fobj)
			}
			fd, _ := fobj["file_data"].(string)
			if !strings.HasPrefix(fd, "data:application/pdf;base64,") {
				t.Errorf("%s file_data corrupted: %q", tc.target, fd)
			}
		} else {
			if got := p["filename"]; got != "document.pdf" {
				t.Errorf("%s input_file filename=%v want document.pdf (%v)", tc.target, got, p)
			}
		}
	}
}

func TestR210InlineTextWithoutNameUsesTxtExtension(t *testing.T) {
	txt := ir.Block{Type: ir.BlockDocument, Media: &ir.Media{
		MediaType: "text/plain",
		Data:      base64.StdEncoding.EncodeToString([]byte("hello world")),
	}}
	p := r210EncodeMediaPart(t, codec.ProtocolChatCompletions, txt)
	fobj := p["file"].(map[string]any)
	if got := fobj["filename"]; got != "document.txt" {
		t.Errorf("text/plain synthesized filename=%v want document.txt", got)
	}
	p2 := r210EncodeMediaPart(t, codec.ProtocolResponses, txt)
	if got := p2["filename"]; got != "document.txt" {
		t.Errorf("responses text/plain synthesized filename=%v want document.txt", got)
	}
}

func TestR210ExistingFilenameAndFileIDOnlyUnchanged(t *testing.T) {
	named := ir.Block{Type: ir.BlockDocument, Media: &ir.Media{
		MediaType: "application/pdf",
		Name:      "spec.pdf",
		Data:      base64.StdEncoding.EncodeToString([]byte("%PDF-1.4\n")),
	}}
	if got := r210EncodeMediaPart(t, codec.ProtocolChatCompletions, named)["file"].(map[string]any)["filename"]; got != "spec.pdf" {
		t.Errorf("explicit filename overwritten: %v", got)
	}

	idOnly := ir.Block{Type: ir.BlockDocument, Media: &ir.Media{
		FileID: "file_abc123",
	}}
	fobj := r210EncodeMediaPart(t, codec.ProtocolChatCompletions, idOnly)["file"].(map[string]any)
	if fobj["file_id"] != "file_abc123" {
		t.Errorf("file_id lost: %v", fobj)
	}
	if _, has := fobj["filename"]; has {
		t.Errorf("file_id-only part must not invent filename: %v", fobj)
	}
}
