package codec_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR69ThinkingDisplayNonBetaGating(t *testing.T) {
	for _, mode := range []string{"adaptive", "enabled"} {
		for _, bad := range []string{"updates", "full", "SUMMARIZED", "none"} {
			tok := &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Display: bad}
			if mode == "adaptive" {
				tok.Adaptive = true
			} else {
				tok.BudgetTokens = 2048
			}
			req := r67BaseReq("claude-sonnet-4-6")
			req.MaxTokens = 4096
			req.ResponseFormat = nil
			req.Thinking = tok
			m, notes := r67Encode(t, req)
			th, _ := m["thinking"].(map[string]any)
			if th == nil {
				t.Fatalf("%s/%s: thinking missing: %v", mode, bad, m)
			}
			if _, ok := th["display"]; ok {
				t.Errorf("%s/%s: invalid display must be omitted: %v", mode, bad, th)
			}
			if !strings.Contains(strings.Join(notes, "\n"), "dropped thinking.display") {
				t.Errorf("%s/%s: expected drop note, got %v", mode, bad, notes)
			}
			if tok.Display != bad {
				t.Errorf("caller Thinking.Display mutated")
			}
		}
	}

	for _, good := range []string{"summarized", "omitted"} {
		for _, adaptive := range []bool{true, false} {
			tok := &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Display: good, Adaptive: adaptive, BudgetTokens: 2048}
			req := r67BaseReq("claude-sonnet-4-6")
			req.MaxTokens = 4096
			req.ResponseFormat = nil
			req.Thinking = tok
			m, _ := r67Encode(t, req)
			th := m["thinking"].(map[string]any)
			if th["display"] != good {
				t.Errorf("valid display %q should be preserved, got %v", good, th)
			}
		}
	}
}
