package gemini

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r257ybDecode(t *testing.T, body string) *ir.Request {
	t.Helper()
	req, err := DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	return req
}

func TestR257YBBuiltInVoiceSnakeInnerKeysFromSDK(t *testing.T) {
	// Exact HTTP body captured from google-genai 3.12.0 GenerateContentConfig(
	// response_modalities=["TEXT","AUDIO"], speech_config=SpeechConfig(...voice_name="Kore")).
	body := `{"model":"gemini-2.5-flash-preview-tts","contents":[{"role":"user","parts":[{"text":"Read aloud"}]}],` +
		`"generationConfig":{"responseModalities":["TEXT","AUDIO"],"speechConfig":{"voice_config":{"prebuilt_voice_config":{"voice_name":"Kore"}}}}}`
	req := r257ybDecode(t, body)
	if len(req.Modalities) != 2 || req.Modalities[0] != "text" || req.Modalities[1] != "audio" {
		t.Fatalf("Modalities = %v, want [text audio]", req.Modalities)
	}
	if req.AudioOut == nil || req.AudioOut.Voice != "Kore" {
		t.Fatalf("AudioOut = %+v, want Voice=Kore", req.AudioOut)
	}
	chatOC, ok := codec.Outbound("chat_completions")
	if !ok {
		t.Fatal("chat_completions outbound not registered")
	}
	out, err := chatOC.EncodeRequest(req)
	if err != nil {
		t.Fatalf("chat EncodeRequest: %v", err)
	}
	var cw struct {
		Modalities []string `json:"modalities"`
		Audio      struct {
			Voice string `json:"voice"`
		} `json:"audio"`
	}
	if err := json.Unmarshal(out, &cw); err != nil {
		t.Fatal(err)
	}
	if len(cw.Modalities) != 2 || cw.Modalities[0] != "text" || cw.Modalities[1] != "audio" || cw.Audio.Voice != "Kore" {
		t.Fatalf("chat cross-family body lost audio output: %s", out)
	}
}

func TestR257YBResponseModalitiesSnakeCaseAndCamelInner(t *testing.T) {
	body := `{"model":"gemini-2.5-flash-preview-tts","contents":[{"role":"user","parts":[{"text":"Speak"}]}],` +
		`"generation_config":{"response_modalities":["AUDIO"],"speechConfig":{"voiceConfig":{"prebuiltVoiceConfig":{"voiceName":"Puck"}}}}}`
	req := r257ybDecode(t, body)
	if len(req.Modalities) != 1 || req.Modalities[0] != "audio" {
		t.Fatalf("Modalities = %v, want [audio]", req.Modalities)
	}
	if req.AudioOut == nil || req.AudioOut.Voice != "Puck" {
		t.Fatalf("AudioOut = %+v, want Voice=Puck", req.AudioOut)
	}
}

func TestR257YBMultiSpeakerVoiceConfigProducesDecodeNote(t *testing.T) {
	body := `{"model":"gemini-2.5-flash-preview-tts","contents":[{"role":"user","parts":[{"text":"Dialog"}]}],` +
		`"generationConfig":{"responseModalities":["AUDIO"],"speechConfig":{"voice_config":{"multi_speaker_voice_config":{"speaker_voice_configs":[]}}}}}`
	req := r257ybDecode(t, body)
	if req.AudioOut != nil {
		t.Fatalf("multiSpeakerVoiceConfig must not fabricate single AudioOut: %+v", req.AudioOut)
	}
	if !strings.Contains(strings.Join(req.DecodeNotes, "; "), "multiSpeakerVoiceConfig") {
		t.Fatalf("DecodeNotes missing multiSpeakerVoiceConfig drop note: %v", req.DecodeNotes)
	}
}

func TestR257YBAudioOutCrossFamilyLossNotesPreserved(t *testing.T) {
	body := `{"model":"gemini-2.5-flash-preview-tts","contents":[{"role":"user","parts":[{"text":"Read"}]}],` +
		`"generationConfig":{"responseModalities":["TEXT","AUDIO"],"speechConfig":{"voiceConfig":{"prebuiltVoiceConfig":{"voiceName":"Kore"}}}}}`
	req := r257ybDecode(t, body)
	anthOC, ok := codec.Outbound("anthropic")
	if !ok {
		t.Fatal("anthropic outbound not registered")
	}
	joined := strings.Join(codec.DescribeLossy(req, "anthropic", anthOC.Caps()), "; ")
	if !strings.Contains(joined, "modalities/audio") {
		t.Fatalf("Anthropic loss note must still report dropped audio modality, got %q", joined)
	}
}

func TestR257YBPositiveNoSpeechConfigLeavesAudioFieldsNil(t *testing.T) {
	for _, body := range []string{
		`{"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}]}`,
		`{"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"temperature":0.5,"maxOutputTokens":64}}`,
	} {
		req := r257ybDecode(t, body)
		if req.Modalities != nil || req.AudioOut != nil {
			t.Fatalf("absent speech config invented audio fields: Modalities=%v AudioOut=%+v", req.Modalities, req.AudioOut)
		}
		if len(req.DecodeNotes) != 0 {
			t.Fatalf("unexpected DecodeNotes: %v", req.DecodeNotes)
		}
	}
}

func TestR257YBPositiveExistingGenerationConfigAndEmptySpeech(t *testing.T) {
	body := `{"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{` +
		`"maxOutputTokens":256,"responseMimeType":"application/json","thinkingConfig":{"thinking_level":"high"},"speechConfig":{}}}`
	req := r257ybDecode(t, body)
	if req.MaxTokens != 256 || req.ResponseFormat == nil || req.ResponseFormat.Kind != ir.ResponseFormatJSON {
		t.Fatalf("existing generationConfig fields drifted: %+v", req)
	}
	if req.Thinking == nil || !req.Thinking.On() || req.Thinking.Effort != "high" {
		t.Fatalf("thinking drifted: %+v", req.Thinking)
	}
	if req.AudioOut != nil || len(req.DecodeNotes) != 0 {
		t.Fatalf("empty speechConfig must be silent: AudioOut=%+v notes=%v", req.AudioOut, req.DecodeNotes)
	}
}
