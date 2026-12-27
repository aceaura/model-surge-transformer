package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	transformer "github.com/aceaura/model-surge-transformer/backend"
)

func TestR154GeminiRejectsPenaltyAndCandidateCountModels(t *testing.T) {
	tf, err := transformer.New()
	if err != nil {
		t.Fatal(err)
	}
	src := `{"model":"up","messages":[{"role":"user","content":"hi"}],"presence_penalty":0.4,"frequency_penalty":0.3,"n":2}`
	gated := []string{"gemini-3.7-flash", "gemini-3.8-flash", "models/gemini-3.7-flash-lite", "gemini-4-hydrogen", "gemini-2.5-flash-preview-tts"}
	for _, model := range gated {
		dec, err := tf.DecodeRequest("chat_completions", []byte(src))
		if err != nil {
			t.Fatal(err)
		}
		enc, err := tf.EncodeRequestFrom("chat_completions", dec.Request, transformer.Target{Protocol: "gemini", NativeModel: model})
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(enc.Body, &m); err != nil {
			t.Fatal(err)
		}
		gc, _ := m["generationConfig"].(map[string]any)
		for _, k := range []string{"presencePenalty", "frequencyPenalty", "candidateCount"} {
			if _, ok := gc[k]; ok {
				t.Errorf("model %s: generationConfig still contains rejected %s: %s", model, k, string(enc.Body))
			}
		}
		joined := ""
		for _, d := range enc.Diagnostics {
			joined += d.Reason + "\n"
		}
		for _, want := range []string{"presence_penalty", "frequency_penalty"} {
			if !strings.Contains(joined, want) || !strings.Contains(joined, "dropped") {
				t.Errorf("model %s: expected dropped note for %s, got %s", model, want, joined)
			}
		}
	}

	for _, model := range []string{"gemini-2.5-flash", "gemini-3-pro-preview", "gemini-3.5-flash"} {
		dec, _ := tf.DecodeRequest("chat_completions", []byte(src))
		enc, err := tf.EncodeRequestFrom("chat_completions", dec.Request, transformer.Target{Protocol: "gemini", NativeModel: model})
		if err != nil {
			t.Fatal(err)
		}
		s := string(enc.Body)
		for _, k := range []string{`"presencePenalty":0.4`, `"frequencyPenalty":0.3`, `"candidateCount":2`} {
			if !strings.Contains(s, k) {
				t.Errorf("control model %s missing %s: %s", model, k, s)
			}
		}
	}
}
