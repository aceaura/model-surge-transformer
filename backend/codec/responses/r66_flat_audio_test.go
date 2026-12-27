package responses_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	"github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r66UserReqWithPart(t *testing.T, part string) (*ir.Request, error) {
	t.Helper()
	body := `{"model":"gpt-4o","input":[{"role":"user","content":[{"type":"input_text","text":"listen"},` + part + `]}]}`
	return responses.DecodeRequest([]byte(body))
}

func r66FirstAudio(req *ir.Request) *ir.Media {
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.Type == ir.BlockAudio && b.Media != nil {
				return b.Media
			}
			if b.Type == ir.BlockToolResult && b.ToolResult != nil {
				for _, cb := range b.ToolResult.Content {
					if cb.Type == ir.BlockAudio && cb.Media != nil {
						return cb.Media
					}
				}
			}
		}
	}
	return nil
}

func TestR66FlatAudioURLDataURLDecodes(t *testing.T) {
	clip := "UklGRiQAAABXQVZFZm10IBAAAAABAAEAQB8AAEAfAAABAAgAZGF0YQAAAAA="
	req, err := r66UserReqWithPart(t, `{"type":"input_audio","audio_url":"data:audio/wav;base64,`+clip+`"}`)
	if err != nil {
		t.Fatalf("flat audio_url decode failed: %v", err)
	}
	m := r66FirstAudio(req)
	if m == nil || m.MediaType != "audio/wav" || m.Data != clip {
		t.Fatalf("unexpected decoded media: %+v", m)
	}

	// 跨族到 chat_completions：音频载荷落到 chat 的 input_audio 槽位而非报错或丢失。
	chatOut, ok := codec.Outbound(codec.ProtocolChatCompletions)
	if !ok {
		t.Fatal("chat outbound missing")
	}
	wire, err := chatOut.EncodeRequest(req)
	if err != nil {
		t.Fatalf("encode decoded audio to chat: %v", err)
	}
	var cm map[string]any
	_ = json.Unmarshal(wire, &cm)
	joined, _ := json.Marshal(cm)
	if !strings.Contains(string(joined), `"input_audio"`) || !strings.Contains(string(joined), clip) {
		t.Fatalf("flat audio payload lost when routed to chat: %s", wire)
	}
}

func TestR66FlatAudioFormatObjectOverridesMime(t *testing.T) {
	req, err := r66UserReqWithPart(t, `{"type":"input_audio","audio_url":"data:application/octet-stream;base64,AAAA","format":{"type":"audio/mpeg"}}`)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	m := r66FirstAudio(req)
	if m == nil || m.MediaType != "audio/mpeg" || m.Data != "AAAA" {
		t.Fatalf("format.type should set MediaType=audio/mpeg, got %+v", m)
	}
	// 同族出站把 mpeg 写成 mp3 短格式嵌套 input_audio（经典 Responses 形态）。
	rOut, _ := codec.Outbound(codec.ProtocolResponses)
	body, err := rOut.EncodeRequest(req)
	if err != nil {
		t.Fatalf("responses re-encode: %v", err)
	}
	var wm map[string]any
	_ = json.Unmarshal(body, &wm)
	found := false
	for _, it := range wm["input"].([]any) {
		imc, _ := it.(map[string]any)
		if imc == nil {
			continue
		}
		parts, _ := imc["content"].([]any)
		for _, pAny := range parts {
			p := pAny.(map[string]any)
			if ia, ok := p["input_audio"].(map[string]any); ok {
				found = true
				if ia["format"] != "mp3" || ia["data"] != "AAAA" {
					t.Fatalf("unexpected nested input_audio: %v", ia)
				}
			}
		}
	}
	if !found {
		t.Fatalf("expected nested input_audio on re-encode, got %s", body)
	}
}

func TestR66FlatAudioPCMFormatAndStringFormat(t *testing.T) {
	req, err := r66UserReqWithPart(t, `{"type":"input_audio","audio_url":"data:audio/pcm;base64,AAAA","format":{"type":"audio/pcm","sample_rate":24000}}`)
	if err != nil {
		t.Fatalf("pcm flat decode: %v", err)
	}
	if m := r66FirstAudio(req); m == nil || m.MediaType != "audio/pcm" {
		t.Fatalf("expected audio/pcm MediaType, got %+v", m)
	}

	// format 兼容裸短格式名串，且与 file_id 组合。
	req2, err := r66UserReqWithPart(t, `{"type":"input_audio","file_id":"file-a1","format":"wav"}`)
	if err != nil {
		t.Fatalf("file_id + string format decode: %v", err)
	}
	m2 := r66FirstAudio(req2)
	if m2 == nil || m2.FileID != "file-a1" || m2.MediaType != "audio/wav" {
		t.Fatalf("unexpected file_id flat audio: %+v", m2)
	}
}

func TestR66FlatAudioFileIDAndToolOutputAndMalformed(t *testing.T) {
	req, err := r66UserReqWithPart(t, `{"type":"input_audio","file_id":"file-only"}`)
	if err != nil {
		t.Fatalf("bare file_id flat audio must not 400: %v", err)
	}
	m := r66FirstAudio(req)
	if m == nil || m.FileID != "file-only" || m.HasPayload() {
		t.Fatalf("expected FileID-only media, got %+v", m)
	}

	// function_call_output 的数组 output 同样走 decodeContent。
	toolBody := `{"model":"gpt-4o","input":[{"type":"function_call","call_id":"call_1","name":"play","arguments":"{}"},{"type":"function_call_output","call_id":"call_1","output":[{"type":"input_audio","audio_url":"data:audio/wav;base64,AAAA"}]}]}`
	if _, err := responses.DecodeRequest([]byte(toolBody)); err != nil {
		t.Fatalf("flat audio in function_call_output should decode: %v", err)
	}

	// 嵌套 input_audio 经典形态不变。
	reqN, err := r66UserReqWithPart(t, `{"type":"input_audio","input_audio":{"data":"AAAA","format":"mp3"}}`)
	if err != nil {
		t.Fatalf("nested input_audio regression: %v", err)
	}
	if mN := r66FirstAudio(reqN); mN == nil || mN.MediaType != "audio/mpeg" || mN.Data != "AAAA" {
		t.Fatalf("nested audio broken: %+v", mN)
	}

	// 三者全无载荷的畸形 part 仍报错，不静默造空音频。
	if _, err := r66UserReqWithPart(t, `{"type":"input_audio"}`); err == nil {
		t.Fatal("payload-less input_audio should still fail")
	}
}
