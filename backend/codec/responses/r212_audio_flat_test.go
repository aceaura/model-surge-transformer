package responses_test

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

func r212EncodeParts(t *testing.T, req *ir.Request) ([]map[string]any, []string) {
	t.Helper()
	oc, ok := codec.Outbound("responses")
	if !ok {
		t.Fatal("responses outbound missing")
	}
	le := oc.(codec.LossyEncoder)
	body, notes, err := le.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy: %v", err)
	}
	var parsed struct {
		Input []struct {
			Type    string           `json:"type"`
			Content []map[string]any `json:"content"`
		} `json:"input"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		t.Fatalf("unmarshal: %v (%s)", err, body)
	}
	var parts []map[string]any
	for _, it := range parsed.Input {
		parts = append(parts, it.Content...)
	}
	return parts, notes
}

func TestR212AudioFileIDEncodesFlatInputAudio(t *testing.T) {
	ic, _ := codec.Inbound("responses")
	inBody := []byte(`{"model":"gpt-audio","input":[{"type":"message","role":"user","content":[{"type":"input_audio","file_id":"file-audio-123","format":{"type":"audio/mp4"}}]}]}`)
	ireq, err := ic.DecodeRequest(inBody)
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	parts, notes := r212EncodeParts(t, ireq)
	var found map[string]any
	for _, p := range parts {
		if p["file_id"] == "file-audio-123" {
			found = p
		}
	}
	if found == nil {
		t.Fatalf("audio file_id part lost: parts=%v notes=%v", parts, notes)
	}
	if found["type"] != "input_audio" {
		t.Errorf("audio file_id encoded as %v, want input_audio: %v", found["type"], found)
	}
}

func TestR212AudioContainersInlineDataURL(t *testing.T) {
	for _, mt := range []string{"audio/ogg", "audio/mp4", "audio/webm"} {
		req := &ir.Request{
			Model:     "gpt-audio",
			MaxTokens: 64,
			Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{
				{Type: ir.BlockText, Text: "listen"},
				{Type: ir.BlockAudio, Media: &ir.Media{MediaType: mt, Data: "AAAA"}},
			}}},
		}
		parts, notes := r212EncodeParts(t, req)
		var audioPart map[string]any
		for _, p := range parts {
			if p["type"] == "input_audio" {
				audioPart = p
			}
		}
		if audioPart == nil {
			t.Errorf("%s inline audio not emitted as input_audio (parts=%v notes=%v)", mt, parts, notes)
			continue
		}
		wantURL := "data:" + mt + ";base64,AAAA"
		if got := audioPart["audio_url"]; got != wantURL {
			t.Errorf("%s audio_url=%v want %s", mt, got, wantURL)
		}
		fobj, ok := audioPart["format"].(map[string]any)
		if !ok || fobj["type"] != mt {
			t.Errorf("%s format=%v want {type:%s}", mt, audioPart["format"], mt)
		}
		for _, n := range notes {
			if strings.Contains(n, "unsupported media type") {
				t.Errorf("%s falsely reported unsupported media type: %s", mt, n)
			}
		}
	}
}

func TestR212AudioControls(t *testing.T) {
	// Classic nested wav stays nested.
	wav := &ir.Request{
		Model:     "gpt-audio",
		MaxTokens: 64,
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{
			{Type: ir.BlockAudio, Media: &ir.Media{MediaType: "audio/wav", Data: "AAAA"}},
		}}},
	}
	parts, _ := r212EncodeParts(t, wav)
	if len(parts) != 1 || parts[0]["type"] != "input_audio" {
		t.Fatalf("wav part missing: %v", parts)
	}
	ia, ok := parts[0]["input_audio"].(map[string]any)
	if !ok || ia["data"] != "AAAA" || ia["format"] != "wav" {
		t.Errorf("wav inline must stay classic nested input_audio, got %v", parts[0])
	}

	// Remote URL-only ogg still downgrades (official input_audio rejects remote URLs) and notes it.
	remote := &ir.Request{
		Model:     "gpt-audio",
		MaxTokens: 64,
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{
			{Type: ir.BlockAudio, Media: &ir.Media{MediaType: "audio/ogg", URL: "https://example.com/a.ogg"}},
		}}},
	}
	parts2, notes2 := r212EncodeParts(t, remote)
	for _, p := range parts2 {
		if p["type"] == "input_audio" {
			t.Errorf("remote URL-only audio must not be sent via input_audio: %v", p)
		}
	}
	if len(notes2) == 0 {
		t.Errorf("remote URL-only audio downgrade must be noted, got nil notes")
	}
}
