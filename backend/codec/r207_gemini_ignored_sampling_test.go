package codec_test

import (
	"strings"
	"testing"
)

func TestR207GeminiIgnoredSamplingReported(t *testing.T) {
	gated := []string{
		"gemini-3.6-flash",
		"gemini-3.7-flash",
		"gemini-3.8-flash",
		"models/gemini-3.6-flash",
		"gemini-4-hydrogen",
		"gemini-4-argon",
		"google/gemini-4-neon",
	}
	for _, model := range gated {
		t.Run(model, func(t *testing.T) {
			m, notes, req := r205EncodeGemini(t, model)
			gc, _ := m["generationConfig"].(map[string]any)
			for _, k := range []string{"temperature", "topP", "topK"} {
				if v, ok := gc[k]; ok {
					t.Errorf("%s: ignored sampling param %s=%v must be omitted so upstream behavior is explicit: %v", model, k, v, gc)
				}
			}
			joined := strings.Join(notes, "\n")
			for _, want := range []string{"dropped temperature", "dropped top_p", "dropped top_k"} {
				if !strings.Contains(joined, want) {
					t.Errorf("%s: expected note %q, got %v", model, want, notes)
				}
			}
			if !strings.Contains(joined, "ignore") {
				t.Errorf("%s: note must explain upstream ignores the parameter, got %v", model, notes)
			}
			if req.Temperature == nil || req.TopP == nil || req.TopK == nil {
				t.Errorf("%s: caller sampling fields mutated", model)
			}
		})
	}
}

func TestR207GeminiIgnoredSamplingControls(t *testing.T) {
	// TTS / latest Nano Banana 仍走 R205 的 400 拒绝 note，不重复报 ignore note。
	m, notes, _ := r205EncodeGemini(t, "gemini-2.5-flash-preview-tts")
	gc, _ := m["generationConfig"].(map[string]any)
	if _, ok := gc["temperature"]; ok {
		t.Fatalf("TTS temperature should still be stripped: %v", gc)
	}
	for _, n := range notes {
		if strings.Contains(n, "dropped temperature") && strings.Contains(n, "ignores") {
			t.Errorf("TTS must only get the 400-rejection temperature note, got %v", notes)
		}
	}
	// 保守集合之外的模型原样保留。
	for _, model := range []string{"gemini-2.5-flash", "gemini-3-pro-preview", "gemini-3.5-flash", "native", "gemini-3.6-flash-image"} {
		m2, notes2, _ := r205EncodeGemini(t, model)
		gc2, _ := m2["generationConfig"].(map[string]any)
		if gc2["temperature"] != 0.7 || gc2["topP"] != 0.9 || gc2["topK"] != float64(40) {
			t.Errorf("%s: sampling params must survive on control model: %v", model, gc2)
		}
		if strings.Contains(strings.Join(notes2, "\n"), "ignores temperature") {
			t.Errorf("%s: unexpected ignored-sampling note: %v", model, notes2)
		}
	}
}
