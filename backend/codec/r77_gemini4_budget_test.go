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

func r77EncodeGemini(t *testing.T, model string, tok *ir.ThinkingConfig) (map[string]any, []string) {
	t.Helper()
	out, _ := codec.Outbound(codec.ProtocolGemini)
	le := out.(codec.LossyEncoder)
	req := &ir.Request{
		Model: model, MaxTokens: 65536, Thinking: tok,
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
	}
	b, notes, err := le.EncodeRequestLossy(req)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := out.EncodeRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(plain, b) {
		t.Fatalf("EncodeRequest != EncodeRequestLossy:\n%s\n%s", plain, b)
	}
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m, notes
}

func TestR77Gemini4ExplicitBudgetFoldsToLevel(t *testing.T) {
	cases := []struct {
		model  string
		budget int
		wantLV string
	}{
		{"gemini-4-pro", 512, "low"},
		{"gemini-4-pro", 1024, "low"},
		{"gemini-4-pro", 2048, "medium"},
		{"gemini-4-pro", 8192, "medium"},
		{"gemini-4-pro", 16384, "high"},
		{"models/gemini-4.1-pro", 500, "low"},
		{"google/gemini-4-argon", 4096, "medium"},
	}
	for _, tc := range cases {
		m, notes := r77EncodeGemini(t, tc.model, &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), BudgetTokens: tc.budget})
		tcfg := r74ThinkingCfg(m)
		if tcfg == nil || tcfg["thinkingLevel"] != tc.wantLV {
			t.Errorf("%s budget=%d: thinkingLevel=%v, want %q", tc.model, tc.budget, tcfg, tc.wantLV)
		}
		if _, has := tcfg["thinkingBudget"]; has {
			t.Errorf("%s budget=%d: thinkingBudget must not appear on Gemini 4: %v", tc.model, tc.budget, tcfg)
		}
		if tcfg["includeThoughts"] != true {
			t.Errorf("%s: includeThoughts should be true when thinking on: %v", tc.model, tcfg)
		}
		if !strings.Contains(strings.Join(notes, "\n"), "replaced thinking budget") {
			t.Errorf("%s: expected loss note for budget fold, got %v", tc.model, notes)
		}
		if strings.Contains(strings.Join(notes, "\n"), "filled in thinking budget") {
			t.Errorf("%s: must not report synthesized budget on Gemini 4: %v", tc.model, notes)
		}
	}
}

func TestR77Gemini4DynamicAndUnmappedBudgetOmitBudget(t *testing.T) {
	for _, budget := range []int{-1, 0} {
		m, notes := r77EncodeGemini(t, "gemini-4-pro", &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), BudgetTokens: budget})
		tcfg := r74ThinkingCfg(m)
		if tcfg == nil {
			t.Fatal("missing thinkingConfig")
		}
		if _, has := tcfg["thinkingBudget"]; has {
			t.Errorf("dynamic/unmapped budget %d should not write thinkingBudget: %v", budget, tcfg)
		}
		if tcfg["thinkingLevel"] != nil {
			t.Errorf("dynamic/unmapped budget %d should leave thinkingLevel to model default, got %v", budget, tcfg)
		}
		if strings.Contains(strings.Join(notes, "\n"), "filled in thinking budget") {
			t.Errorf("dynamic budget must not report filled budget: %v", notes)
		}
	}
}

func TestR77Gemini3And25BudgetBehaviorUnchanged(t *testing.T) {
	// Gemini 3 显式预算仍写 thinkingBudget。
	m, _ := r77EncodeGemini(t, "gemini-3-pro", &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), BudgetTokens: 4096})
	if tcfg := r74ThinkingCfg(m); tcfg == nil || tcfg["thinkingBudget"] != float64(4096) {
		t.Errorf("gemini-3-pro explicit budget changed: %v", tcfg)
	}
	// Gemini 3 effort 路径仍走原生 thinkingLevel。
	m2, _ := r77EncodeGemini(t, "gemini-4-pro", &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Effort: "high"})
	if tcfg := r74ThinkingCfg(m2); tcfg == nil || tcfg["thinkingLevel"] != "high" {
		t.Errorf("gemini-4-pro effort path should use native thinkingLevel: %v", tcfg)
	}
}
