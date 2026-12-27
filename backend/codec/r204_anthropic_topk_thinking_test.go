package codec_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR204AnthropicThinkingStripsTopK(t *testing.T) {
	cases := []struct {
		name  string
		model string
		th    *ir.ThinkingConfig
	}{
		{"sonnet46-extended", "claude-sonnet-4-6", &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), BudgetTokens: 4096}},
		{"opus46-extended", "claude-opus-4-6", &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), BudgetTokens: 4096}},
		{"sonnet46-adaptive", "claude-sonnet-4-6", &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Adaptive: true}},
		{"opus45-extended", "claude-opus-4-5-20251101", &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), BudgetTokens: 4096}},
		{"haiku45-extended", "claude-haiku-4-5", &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), BudgetTokens: 4096}},
		{"3-5-sonnet-extended", "claude-3-5-sonnet-20241022", &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), BudgetTokens: 4096}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := r68SamplingReq(tc.model)
			req.MaxTokens = 8192
			req.Thinking = tc.th
			m, notes := r67Encode(t, req)
			if _, ok := m["top_k"]; ok {
				t.Errorf("%s: top_k must be stripped while thinking is enabled, got %v", tc.model, m["top_k"])
			}
			if m["thinking"] == nil && m["output_config"] == nil {
				t.Errorf("%s: thinking config was unexpectedly lost: %v", tc.model, m)
			}
			joined := strings.Join(notes, "\n")
			if !strings.Contains(joined, "top_k") {
				t.Errorf("%s: expected a top_k drop note, got %v", tc.model, notes)
			}
			for _, n := range notes {
				if strings.Contains(n, "top_k") && strings.Contains(n, "clamped") {
					t.Errorf("%s: top_k note must not say clamped: %q", tc.model, n)
				}
			}
			if req.TopK == nil || *req.TopK != 40 {
				t.Errorf("%s: caller TopK mutated", tc.model)
			}
		})
	}
}

func TestR204AnthropicThinkingOffOrUnknownKeepsTopK(t *testing.T) {
	// 显式关闭思考：非 adaptive-only 模型保留 top_k。
	req := r68SamplingReq("claude-sonnet-4-6")
	req.MaxTokens = 8192
	req.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOff()}
	m, _ := r67Encode(t, req)
	if m["top_k"] != float64(40) {
		t.Errorf("thinking disabled on claude-sonnet-4-6 must keep top_k=40, got %v", m["top_k"])
	}

	// 预算与 max_tokens 冲突导致 thinking 被关掉后，也不得误剥 top_k。
	req2 := r68SamplingReq("claude-sonnet-4-6")
	req2.MaxTokens = 1000
	req2.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), BudgetTokens: 900}
	m2, _ := r67Encode(t, req2)
	if _, hasThinking := m2["thinking"]; hasThinking {
		t.Fatalf("expected thinking to be disabled for tiny max_tokens, got %v", m2["thinking"])
	}
	if m2["top_k"] != float64(40) {
		t.Errorf("thinking dropped by shaping must keep top_k=40, got %v", m2["top_k"])
	}

	// 未识别模型 fail-open。
	req3 := r68SamplingReq("custom-route-alias")
	req3.MaxTokens = 8192
	req3.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), BudgetTokens: 4096}
	m3, _ := r67Encode(t, req3)
	if m3["top_k"] != float64(40) {
		t.Errorf("unrecognized model must fail open and keep top_k, got %v", m3["top_k"])
	}
}
