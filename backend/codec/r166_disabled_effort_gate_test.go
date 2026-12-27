package codec_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestDisabledThinkingStripsEffortOnNonEffortModels(t *testing.T) {
	for _, model := range []string{"claude-haiku-4-5-20251001", "claude-sonnet-4-5-20250929", "claude-3-5-sonnet-20241022"} {
		for _, eff := range []string{"high", "low"} {
			req := r67BaseReq(model)
			req.ResponseFormat = nil
			req.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOff(), Effort: eff}
			m, notes := r67Encode(t, req)
			th, _ := m["thinking"].(map[string]any)
			if th == nil || th["type"] != "disabled" {
				t.Errorf("%s eff=%s: thinking disabled must be kept, got %v", model, eff, m["thinking"])
			}
			if oc, ok := m["output_config"].(map[string]any); ok {
				if _, hasEff := oc["effort"]; hasEff {
					t.Errorf("%s eff=%s: unsupported output_config.effort still emitted: %v", model, eff, oc)
				}
			}
			if !strings.Contains(strings.Join(notes, "\n"), "dropped thinking effort") {
				t.Errorf("%s eff=%s: expected 'dropped thinking effort' note, got %v", model, eff, notes)
			}
		}
	}
}

func TestDisabledThinkingSnapsEffortLadderWhenSupported(t *testing.T) {
	model := "claude-opus-4-5-20251101"
	req := r67BaseReq(model)
	req.ResponseFormat = nil
	req.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOff(), Effort: "max"}
	m, notes := r67Encode(t, req)
	th, _ := m["thinking"].(map[string]any)
	if th == nil || th["type"] != "disabled" {
		t.Errorf("thinking disabled must stay: %v", m["thinking"])
	}
	oc, _ := m["output_config"].(map[string]any)
	if oc["effort"] != "high" {
		t.Errorf("effort max on Opus 4.5 ladder snapped = %v, want high", oc["effort"])
	}
	if !strings.Contains(strings.Join(notes, "\n"), "thinking effort") {
		t.Errorf("expected ladder snap note, got %v", notes)
	}
}

func TestDisabledThinkingKeepsLowerEffortOnNativeEffortModels(t *testing.T) {
	for _, model := range []string{"claude-opus-4-7", "claude-haiku-5"} {
		req := r67BaseReq(model)
		req.ResponseFormat = nil
		req.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOff(), Effort: "low"}
		m, _ := r67Encode(t, req)
		th, _ := m["thinking"].(map[string]any)
		if th == nil || th["type"] != "disabled" {
			t.Errorf("%s: thinking disabled expected, got %v", model, m["thinking"])
		}
		oc, _ := m["output_config"].(map[string]any)
		if oc["effort"] != "low" {
			t.Errorf("%s: effort low must be preserved on native effort model, got %v", model, oc["effort"])
		}
	}
}
