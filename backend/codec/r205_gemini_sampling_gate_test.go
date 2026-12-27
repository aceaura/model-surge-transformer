package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r205EncodeGemini(t *testing.T, model string) (map[string]any, []string, *ir.Request) {
	t.Helper()
	tp := 0.7
	pp := 0.9
	tk := 40
	req := &ir.Request{
		Model: model, MaxTokens: 512, Temperature: &tp, TopP: &pp, TopK: &tk,
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
	}
	out, ok := codec.Outbound(codec.ProtocolGemini)
	if !ok {
		t.Fatal("gemini outbound codec not registered")
	}
	body, notes, err := out.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy(%s): %v", model, err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	return m, notes, req
}

func TestR205GeminiTTSSamplingGate(t *testing.T) {
	gated := []string{
		"gemini-2.5-flash-preview-tts",
		"models/gemini-2.5-flash-preview-tts",
		"gemini-2.5-pro-preview-tts",
		"google/gemini-2.5-flash-preview-tts",
		"gemini-nano-banana-3",
		"models/gemini-nano-banana-3",
	}
	for _, model := range gated {
		t.Run(model, func(t *testing.T) {
			m, notes, req := r205EncodeGemini(t, model)
			gc, _ := m["generationConfig"].(map[string]any)
			for _, k := range []string{"temperature", "topP", "topK"} {
				if v, ok := gc[k]; ok {
					t.Errorf("%s: generationConfig must not contain %s=%v on TTS/latest Nano Banana: %v", model, k, v, gc)
				}
			}
			if gc["maxOutputTokens"] != float64(512) {
				t.Errorf("%s: maxOutputTokens should remain untouched by sampling gate: %v", model, gc["maxOutputTokens"])
			}
			joined := strings.Join(notes, "\n")
			for _, want := range []string{"dropped temperature", "dropped top_p", "dropped top_k"} {
				if !strings.Contains(joined, want) {
					t.Errorf("%s: expected note containing %q, got %v", model, want, notes)
				}
			}
			if req.Temperature == nil || req.TopP == nil || req.TopK == nil {
				t.Errorf("%s: caller sampling fields mutated", model)
			}
		})
	}
}

func TestR205GeminiSamplingGateControlsKeepSampling(t *testing.T) {
	controls := []string{
		"gemini-2.5-flash",
		"gemini-3-pro-preview",
		"gemini-3.1-flash-image",
		"gemini-2.5-flash-image",
		"gemini-nano-banana-2.1",
		"custom-gemini-alias",
	}
	for _, model := range controls {
		t.Run(model, func(t *testing.T) {
			m, _, _ := r205EncodeGemini(t, model)
			gc, _ := m["generationConfig"].(map[string]any)
			if gc["temperature"] != 0.7 || gc["topP"] != 0.9 || gc["topK"] != float64(40) {
				t.Errorf("%s: sampling params must survive on non-gated model: %v", model, gc)
			}
		})
	}
}
