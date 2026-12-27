package codec_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r74GeminiEncode(t *testing.T, model string, tok *ir.ThinkingConfig) (map[string]any, []string) {
	t.Helper()
	out, ok := codec.Outbound(codec.ProtocolGemini)
	if !ok {
		t.Fatal("no gemini outbound codec")
	}
	req := &ir.Request{
		Model: model, MaxTokens: 65536, Thinking: tok,
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
	}
	le := out.(codec.LossyEncoder)
	b, notes, err := le.EncodeRequestLossy(req)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := out.EncodeRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(plain, b) {
		t.Fatalf("EncodeRequest and EncodeRequestLossy bytes differ:\n%s\n%s", plain, b)
	}
	if req.Thinking != nil && tok != nil && req.Thinking.Off() != tok.Off() {
		t.Fatal("caller Thinking mutated")
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m, notes
}

func r74ThinkingCfg(m map[string]any) map[string]any {
	gc, _ := m["generationConfig"].(map[string]any)
	if gc == nil {
		return nil
	}
	tc, _ := gc["thinkingConfig"].(map[string]any)
	return tc
}

func TestR74Gemini3OffRewritesToLowestLevel(t *testing.T) {
	cases := map[string]string{
		"gemini-3-pro":                "low",
		"gemini-3-pro-preview":        "low",
		"gemini-3-flash":              "minimal",
		"gemini-3.1-flash-lite":       "minimal",
		"gemini-3.1-flash-lite-image": "minimal",
		"gemini-3.5-flash":            "minimal",
		"gemini-3.5-flash-lite":       "minimal",
		"gemini-3.6-flash":            "minimal",
		"gemini-3.7-flash":            "low",
		"gemini-3.1-pro":              "low",
		"models/gemini-3-pro-preview": "low",
	}
	for model, wantLevel := range cases {
		m, notes := r74GeminiEncode(t, model, &ir.ThinkingConfig{Enabled: ir.ThinkingOff()})
		tc := r74ThinkingCfg(m)
		if tc == nil {
			t.Fatalf("%s: missing thinkingConfig", model)
		}
		if tc["thinkingLevel"] != wantLevel {
			t.Errorf("%s: thinkingLevel = %v, want %q", model, tc["thinkingLevel"], wantLevel)
		}
		if _, has := tc["thinkingBudget"]; has {
			t.Errorf("%s: thinkingBudget must be omitted on Gemini 3+ off: %v", model, tc)
		}
		if tc["includeThoughts"] == true {
			t.Errorf("%s: includeThoughts must not be true on off: %v", model, tc)
		}
		if !strings.Contains(strings.Join(notes, "\n"), "replaced thinking off") {
			t.Errorf("%s: expected loss note, got %v", model, notes)
		}
	}
}

func TestR74Gemini25ProOffOmitsThinkingConfig(t *testing.T) {
	for _, model := range []string{"gemini-2.5-pro", "gemini-2.5-pro-preview", "models/gemini-2.5-pro", "google/gemini-2.5-pro"} {
		m, notes := r74GeminiEncode(t, model, &ir.ThinkingConfig{Enabled: ir.ThinkingOff()})
		if tc := r74ThinkingCfg(m); tc != nil {
			t.Errorf("%s: thinkingConfig should be omitted, got %v", model, tc)
		}
		if !strings.Contains(strings.Join(notes, "\n"), "dropped thinking") {
			t.Errorf("%s: expected dropped thinking note, got %v", model, notes)
		}
	}
}

func TestR74OtherGeminiModelsKeepBudgetZeroOff(t *testing.T) {
	for _, model := range []string{"gemini-2.5-flash", "gemini-2.5-flash-lite", "gemini-2.0-flash", "m"} {
		m, notes := r74GeminiEncode(t, model, &ir.ThinkingConfig{Enabled: ir.ThinkingOff()})
		tc := r74ThinkingCfg(m)
		if tc == nil || tc["thinkingBudget"] != float64(0) {
			t.Errorf("%s: thinkingBudget = %v, want 0", model, tc)
		}
		if tc["thinkingLevel"] != nil || tc["includeThoughts"] == true {
			t.Errorf("%s: unexpected extra fields: %v", model, tc)
		}
		if strings.Contains(strings.Join(notes, "\n"), "thinking off") {
			t.Errorf("%s: unexpected thinking off note: %v", model, notes)
		}
	}
}

func TestR74Gemini25ProThinkingOnUnchanged(t *testing.T) {
	m, _ := r74GeminiEncode(t, "gemini-2.5-pro", &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Effort: "high"})
	tc := r74ThinkingCfg(m)
	if tc == nil || tc["thinkingBudget"] != float64(24576) {
		t.Errorf("gemini-2.5-pro high budget changed: %v", tc)
	}
}
