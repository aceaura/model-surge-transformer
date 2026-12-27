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
)

func r241rcChatAudioToGemini(t *testing.T, format string) (map[string]any, []string) {
	t.Helper()
	in, ok := codec.Inbound(codec.ProtocolChatCompletions)
	if !ok {
		t.Fatalf("chat inbound not registered")
	}
	body := `{"model":"gpt-4o-audio-preview","messages":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"QUJDREVGRw==","format":"` + format + `"}}]}]}`
	return r241rcEncodeGemini(t, in, body)
}

func r241rcResponsesAudioToGemini(t *testing.T, format string) (map[string]any, []string) {
	t.Helper()
	in, ok := codec.Inbound(codec.ProtocolResponses)
	if !ok {
		t.Fatalf("responses inbound not registered")
	}
	body := `{"model":"gpt-4o-audio-preview","input":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"QUJDREVGRw==","format":"` + format + `"}}]}]}`
	return r241rcEncodeGemini(t, in, body)
}

func r241rcEncodeGemini(t *testing.T, in codec.InboundCodec, body string) (map[string]any, []string) {
	t.Helper()
	out, ok := codec.Outbound(codec.ProtocolGemini)
	if !ok {
		t.Fatalf("gemini outbound not registered")
	}
	req, err := in.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	lossy := out.(codec.LossyEncoder)
	raw, notes, err := lossy.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return doc, notes
}

func r241rcAssertInlineMIME(t *testing.T, doc map[string]any, notes []string, wantMIME string) {
	t.Helper()
	contents, _ := doc["contents"].([]any)
	if len(contents) == 0 {
		t.Fatalf("no contents: %v", doc)
	}
	c0 := contents[0].(map[string]any)
	parts := c0["parts"].([]any)
	var inline map[string]any
	for _, p := range parts {
		if m, ok := p.(map[string]any); ok {
			if b, ok := m["inlineData"].(map[string]any); ok {
				inline = b
			}
			if txt, ok := m["text"].(string); ok && strings.Contains(txt, "attachment omitted") {
				t.Fatalf("audio downgraded to text placeholder: %q", txt)
			}
		}
	}
	if inline == nil {
		t.Fatalf("no inlineData part produced: %v", parts)
	}
	if inline["mimeType"] != wantMIME {
		t.Fatalf("mimeType got %v, want %s", inline["mimeType"], wantMIME)
	}
	if inline["data"] != "QUJDREVGRw==" {
		t.Fatalf("audio base64 payload changed: %v", inline["data"])
	}
	for _, n := range notes {
		if strings.Contains(n, "unsupported media type") {
			t.Fatalf("unexpected unsupported media note: %v", notes)
		}
	}
}

func TestR241RAChatInputAudioOpusToGemini(t *testing.T) {
	doc, notes := r241rcChatAudioToGemini(t, "opus")
	r241rcAssertInlineMIME(t, doc, notes, "audio/ogg")
}

func TestR241RAChatInputAudioXAACtoGemini(t *testing.T) {
	doc, notes := r241rcChatAudioToGemini(t, "x-aac")
	r241rcAssertInlineMIME(t, doc, notes, "audio/aac")
}

func TestR241RAResponsesInputAudioOpusToGemini(t *testing.T) {
	doc, notes := r241rcResponsesAudioToGemini(t, "opus")
	r241rcAssertInlineMIME(t, doc, notes, "audio/ogg")
}

func TestR241RAResponsesInputAudioXAACtoGemini(t *testing.T) {
	doc, notes := r241rcResponsesAudioToGemini(t, "x-aac")
	r241rcAssertInlineMIME(t, doc, notes, "audio/aac")
}

func TestR241RAPositiveChatInputAudioWavToGemini(t *testing.T) {
	doc, notes := r241rcChatAudioToGemini(t, "wav")
	r241rcAssertInlineMIME(t, doc, notes, "audio/wav")
}

func TestR241RAPositiveChatInputAudioMP3ToGemini(t *testing.T) {
	doc, notes := r241rcChatAudioToGemini(t, "mp3")
	r241rcAssertInlineMIME(t, doc, notes, "audio/mpeg")
}

func TestR241RAPositiveResponsesUnknownAudioFormatKeepsPrefix(t *testing.T) {
	in, _ := codec.Inbound(codec.ProtocolResponses)
	body := `{"model":"m","input":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"AAAA","format":"customcodec"}}]}]}`
	req, err := in.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	found := false
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.Media != nil {
				found = true
				if b.Media.MediaType != "audio/customcodec" {
					t.Fatalf("fallback audio MediaType got %q, want audio/customcodec", b.Media.MediaType)
				}
			}
		}
	}
	if !found {
		t.Fatalf("no media block decoded")
	}
}
