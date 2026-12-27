package responses

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r185DecodeSingleMedia(t *testing.T, part string) *ir.Media {
	t.Helper()
	ic, ok := codec.Inbound("responses")
	if !ok {
		t.Fatal("responses inbound not registered")
	}
	body := `{"model":"gpt-5","input":[{"role":"user","content":[{"type":"input_text","text":"summarize"},` + part + `]}]}`
	ireq, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	for _, m := range ireq.Messages {
		for _, b := range m.Content {
			if b.Media != nil {
				return b.Media
			}
		}
	}
	t.Fatalf("no media block decoded from %s", part)
	return nil
}

func TestInputFileURLDecodedIntoMediaURL(t *testing.T) {
	ic, ok := codec.Inbound("responses")
	if !ok {
		t.Fatal("responses inbound not registered")
	}
	body := `{"model":"gpt-5","input":[{"role":"user","content":[{"type":"input_text","text":"summarize"},{"type":"input_file","filename":"report.pdf","file_url":"https://example.com/report.pdf"}]}]}`
	ireq, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	var found *ir.Block
	for i := range ireq.Messages {
		for j := range ireq.Messages[i].Content {
			b := &ireq.Messages[i].Content[j]
			if b.Media != nil {
				found = b
			}
		}
	}
	if found == nil {
		t.Fatalf("file_url document missing after decode: %+v", ireq.Messages)
	}
	if found.Type != ir.BlockDocument {
		t.Errorf("Type=%q want BlockDocument", found.Type)
	}
	if found.Media.URL != "https://example.com/report.pdf" || found.Media.Data != "" {
		t.Errorf("Media URL/Data = %q/%q, want URL only", found.Media.URL, found.Media.Data)
	}

	// Official minimal form without filename: type inferred from URL extension.
	m := r185DecodeSingleMedia(t, `{"type":"input_file","file_url":"https://www.berkshirehathaway.com/letters/2024ltr.pdf"}`)
	if m.URL != "https://www.berkshirehathaway.com/letters/2024ltr.pdf" {
		t.Errorf("minimal file_url URL=%q", m.URL)
	}
	mOnly := r185DecodeBlockType(t, `{"type":"input_file","file_url":"https://www.berkshirehathaway.com/letters/2024ltr.pdf"}`)
	if mOnly != ir.BlockDocument {
		t.Errorf("minimal file_url block type=%q want document", mOnly)
	}
}

func r185DecodeBlockType(t *testing.T, part string) ir.BlockType {
	t.Helper()
	ic, _ := codec.Inbound("responses")
	ireq, err := ic.DecodeRequest([]byte(`{"model":"gpt-5","input":[{"role":"user","content":[` + part + `]}]}`))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	for _, m := range ireq.Messages {
		for _, b := range m.Content {
			if b.Media != nil {
				return b.Type
			}
		}
	}
	t.Fatal("no media block")
	return ""
}

func TestInputFileURLReachesAnthropicAndGeminiWithoutDrop(t *testing.T) {
	ic, _ := codec.Inbound("responses")
	ireq, err := ic.DecodeRequest([]byte(`{"model":"gpt-5","input":[{"role":"user","content":[{"type":"input_text","text":"summarize"},{"type":"input_file","filename":"report.pdf","file_url":"https://example.com/report.pdf"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}

	ao, _ := codec.Outbound("anthropic")
	abody, anotes, err := ao.(codec.LossyEncoder).EncodeRequestLossy(ireq)
	if err != nil {
		t.Fatalf("anthropic encode: %v", err)
	}
	ajoin := strings.Join(anotes, "\n")
	if strings.Contains(ajoin, "no payload") || strings.Contains(ajoin, "dropped document blocks") || strings.Contains(ajoin, "dropped file blocks") {
		t.Errorf("anthropic notes report dropped/no-payload media: %v", anotes)
	}
	var am map[string]any
	if err := json.Unmarshal(abody, &am); err != nil {
		t.Fatal(err)
	}
	foundURLSource := false
	for _, mraw := range am["messages"].([]any) {
		content, ok := mraw.(map[string]any)["content"].([]any)
		if !ok {
			continue
		}
		for _, braw := range content {
			bm, ok := braw.(map[string]any)
			if !ok || bm["type"] != "document" {
				continue
			}
			src, _ := bm["source"].(map[string]any)
			if src["type"] == "url" && src["url"] == "https://example.com/report.pdf" {
				foundURLSource = true
			}
		}
	}
	if !foundURLSource {
		t.Errorf("anthropic body lacks document url source: %s", abody)
	}

	goOut, _ := codec.Outbound("gemini")
	gbody, gnotes, err := goOut.(codec.LossyEncoder).EncodeRequestLossy(ireq)
	if err != nil {
		t.Fatalf("gemini encode: %v", err)
	}
	for _, n := range gnotes {
		if strings.Contains(n, "no payload") {
			t.Errorf("gemini note claims no payload: %s", n)
		}
	}
	var gm map[string]any
	json.Unmarshal(gbody, &gm)
	foundFileURI := false
	for _, craw := range gm["contents"].([]any) {
		for _, praw := range craw.(map[string]any)["parts"].([]any) {
			if fd, ok := praw.(map[string]any)["fileData"].(map[string]any); ok {
				if fd["fileUri"] == "https://example.com/report.pdf" {
					foundFileURI = true
				}
			}
		}
	}
	if !foundFileURI {
		t.Errorf("gemini body lacks fileData.fileUri: %s", gbody)
	}
}

func TestInputFilePrecedenceDataOverURLOverFileID(t *testing.T) {
	dataURI := "data:application/pdf;base64,JVBERi0xLjQK"
	m1 := r185DecodeSingleMedia(t, `{"type":"input_file","filename":"a.pdf","file_data":"`+dataURI+`","file_url":"https://example.com/other.pdf"}`)
	if m1.Data == "" || m1.URL != "" {
		t.Errorf("file_data should win over file_url: Data=%q URL=%q", m1.Data, m1.URL)
	}

	m2 := r185DecodeSingleMedia(t, `{"type":"input_file","filename":"a.pdf","file_url":"https://example.com/u.pdf","file_id":"file_123"}`)
	if m2.URL != "https://example.com/u.pdf" || m2.FileID != "" {
		t.Errorf("file_url should win over file_id: URL=%q FileID=%q", m2.URL, m2.FileID)
	}

	m3 := r185DecodeSingleMedia(t, `{"type":"input_file","filename":"a.pdf","file_id":"file_123"}`)
	if m3.FileID != "file_123" || m3.URL != "" {
		t.Errorf("file_id only changed: FileID=%q URL=%q", m3.FileID, m3.URL)
	}
}
