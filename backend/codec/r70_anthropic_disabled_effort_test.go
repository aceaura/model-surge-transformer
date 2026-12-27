package codec_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR70Opus5Haiku5DisabledRejectedAtHighEffort(t *testing.T) {
	for _, model := range []string{"claude-opus-5", "claude-haiku-5", "claude-opus-5-5"} {
		for _, eff := range []string{"xhigh", "max"} {
			req := r67BaseReq(model)
			req.ResponseFormat = nil
			req.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOff(), Effort: eff}
			m, notes := r67Encode(t, req)
			if _, ok := m["thinking"]; ok {
				t.Errorf("%s effort=%s: thinking.disabled must be omitted, got %v", model, eff, m["thinking"])
			}
			oc, _ := m["output_config"].(map[string]any)
			if oc["effort"] != eff {
				t.Errorf("%s effort=%s: effort must survive, got %v", model, eff, m["output_config"])
			}
			if !strings.Contains(strings.Join(notes, "\n"), "dropped thinking.type disabled") {
				t.Errorf("%s: expected drop note, got %v", model, notes)
			}
			if !req.Thinking.Off() {
				t.Errorf("caller Thinking.Enabled mutated")
			}
		}
	}
}

func TestR70Opus5Haiku5DisabledKeptAtLowerEffortOrAbsent(t *testing.T) {
	for _, model := range []string{"claude-opus-5", "claude-haiku-5", "claude-opus-4-7"} {
		for _, eff := range []string{"", "low", "medium", "high"} {
			req := r67BaseReq(model)
			req.ResponseFormat = nil
			req.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOff(), Effort: eff}
			m, _ := r67Encode(t, req)
			th, _ := m["thinking"].(map[string]any)
			if th == nil || th["type"] != "disabled" {
				t.Errorf("%s effort=%q: disabled thinking should be sent, got %v", model, eff, m["thinking"])
			}
		}
	}
}
