package codec_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r68SamplingReq(model string) *ir.Request {
	t := 0.7
	p := 0.9
	k := 40
	return &ir.Request{
		Model:       model,
		MaxTokens:   1024,
		Temperature: &t,
		TopP:        &p,
		TopK:        &k,
		Messages:    []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
	}
}

func TestR68AdaptiveOnlyModelsStripSamplingWithoutThinkingFlag(t *testing.T) {
	for _, model := range []string{
		"claude-opus-4-7", "claude-opus-4-8", "claude-opus-5",
		"us.anthropic.claude-sonnet-5-20261101", "claude-haiku-5",
		"claude-fable-5", "claude-mythos-5", "claude-mythos-preview",
	} {
		req := r68SamplingReq(model)
		m, notes := r67Encode(t, req)
		for _, key := range []string{"temperature", "top_p", "top_k"} {
			if _, ok := m[key]; ok {
				t.Errorf("%s: %s must be omitted on adaptive-only model, got %v", model, key, m[key])
			}
		}
		joined := strings.Join(notes, "\n")
		for _, want := range []string{"dropped temperature", "dropped top_p", "dropped top_k"} {
			if !strings.Contains(joined, want) {
				t.Errorf("%s: expected note %q, got %v", model, want, notes)
			}
		}
		// 调用方原始 IR 不被改写。
		if req.Temperature == nil || req.TopP == nil || req.TopK == nil {
			t.Errorf("%s: caller sampling fields mutated to nil", model)
		}
	}
}

func TestR68NonAdaptiveOnlyModelsKeepSamplingWhenThinkingOff(t *testing.T) {
	for _, model := range []string{
		"claude-sonnet-4-6", "claude-opus-4-6", "claude-opus-4-5",
		"claude-sonnet-4-5-20250929", "claude-haiku-4-5", "claude-3-5-sonnet-20241022",
		"custom-route-alias", "m",
	} {
		m, _ := r67Encode(t, r68SamplingReq(model))
		if m["temperature"] != 0.7 || m["top_p"] != 0.9 || m["top_k"] != float64(40) {
			t.Errorf("%s: sampling params should survive without thinking: %v %v %v",
				model, m["temperature"], m["top_p"], m["top_k"])
		}
	}
}

func TestR68AdaptiveOnlySamplingStillStrippedWhenCallerTriesDisabledThinking(t *testing.T) {
	// 恒开思考模型上 disabled 被省略后请求实际仍走 adaptive，采样参数依然不能发。
	req := r68SamplingReq("claude-fable-5")
	req.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOff(), Effort: "low"}
	m, _ := r67Encode(t, req)
	if _, ok := m["temperature"]; ok {
		t.Fatalf("temperature must not reappear via disabled thinking on Fable: %v", m)
	}
	if _, ok := m["top_k"]; ok {
		t.Fatalf("top_k must not reappear on Fable: %v", m)
	}
}
