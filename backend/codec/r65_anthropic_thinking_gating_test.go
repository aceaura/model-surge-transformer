package codec_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r65EncodeAnthropic(t *testing.T, req *ir.Request) (map[string]any, []string, []byte) {
	t.Helper()
	out, ok := codec.Outbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("anthropic outbound not registered")
	}
	lossy, ok := out.(codec.LossyEncoder)
	if !ok {
		t.Fatal("anthropic outbound does not implement LossyEncoder")
	}
	body, notes, err := lossy.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy: %v", err)
	}
	body2, err := out.EncodeRequest(req)
	if err != nil {
		t.Fatalf("EncodeRequest: %v", err)
	}
	if !bytes.Equal(body, body2) {
		t.Fatalf("EncodeRequest and EncodeRequestLossy bodies diverge:\n%s\n%s", body, body2)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("unmarshal wire body: %v", err)
	}
	return m, notes, body
}

func r65ThinkingMap(m map[string]any) map[string]any {
	th, _ := m["thinking"].(map[string]any)
	return th
}

func r65Effort(m map[string]any) (string, bool) {
	oc, _ := m["output_config"].(map[string]any)
	if oc == nil {
		return "", false
	}
	e, ok := oc["effort"].(string)
	return e, ok
}

func TestR65AdaptiveDowngradedOnNonAdaptiveModels(t *testing.T) {
	for _, model := range []string{
		"claude-sonnet-4-5", "claude-opus-4-5", "claude-haiku-4-5",
		"claude-sonnet-4-20250514", "claude-3-7-sonnet-latest",
		"us.anthropic.claude-sonnet-4-5-20250929-v1:0",
	} {
		req := &ir.Request{
			Model:     model,
			MaxTokens: 8192,
			Thinking: &ir.ThinkingConfig{
				Enabled: ir.ThinkingOn(), Adaptive: true, Effort: "high",
			},
			Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
		}
		m, notes, _ := r65EncodeAnthropic(t, req)
		th := r65ThinkingMap(m)
		if th["type"] != "enabled" {
			t.Errorf("%s: thinking.type = %v, want enabled (%v)", model, th["type"], m["thinking"])
		}
		budget, _ := th["budget_tokens"].(float64)
		if budget < 1024 || budget >= 8192 {
			t.Errorf("%s: budget_tokens = %v out of [1024, 8192)", model, budget)
		}
		// 调用方的原始 IR 不被改写（同一请求可换模型/协议重试）。
		if !req.Thinking.Adaptive || req.Thinking.BudgetTokens != 0 {
			t.Errorf("%s: caller request mutated: %+v", model, *req.Thinking)
		}
		joined := strings.Join(notes, "\n")
		if !strings.Contains(joined, "rewrote thinking.type") {
			t.Errorf("%s: expected non-loss rewrote thinking.type note, got %v", model, notes)
		}
	}
}

func TestR65AdaptiveSupportedModelsPassThrough(t *testing.T) {
	for _, model := range []string{
		"claude-sonnet-4-6", "claude-opus-4-6", "claude-opus-4-7",
		"claude-opus-5", "claude-sonnet-5", "m",
	} {
		req := &ir.Request{
			Model:     model,
			MaxTokens: 8192,
			Thinking:  &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Adaptive: true, Display: "summarized"},
			Messages:  []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
		}
		m, _, _ := r65EncodeAnthropic(t, req)
		th := r65ThinkingMap(m)
		if th["type"] != "adaptive" || th["display"] != "summarized" {
			t.Errorf("%s: expected adaptive thinking passthrough, got %v", model, th)
		}
	}
}

func TestR65EnabledRewrittenOnAdaptiveOnlyModels(t *testing.T) {
	for _, model := range []string{
		"claude-opus-4-7", "claude-opus-4-8", "claude-opus-5", "claude-sonnet-5",
	} {
		req := &ir.Request{
			Model:     model,
			MaxTokens: 8192,
			Thinking:  &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), BudgetTokens: 4096},
			Messages:  []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
		}
		m, notes, _ := r65EncodeAnthropic(t, req)
		th := r65ThinkingMap(m)
		if th["type"] != "adaptive" {
			t.Errorf("%s: expected adaptive on adaptive-only model, got %v", model, th)
		}
		if _, hasBudget := th["budget_tokens"]; hasBudget {
			t.Errorf("%s: adaptive body must not carry budget_tokens: %v", model, th)
		}
		if !strings.Contains(strings.Join(notes, "\n"), "rewrote thinking.type") {
			t.Errorf("%s: missing rewrite note: %v", model, notes)
		}
	}
	// Mythos Preview 仍收 enabled：不改写为 adaptive。
	req := &ir.Request{
		Model: "claude-mythos-preview", MaxTokens: 8192,
		Thinking: &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), BudgetTokens: 4096},
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
	}
	m, _, _ := r65EncodeAnthropic(t, req)
	if r65ThinkingMap(m)["type"] != "enabled" {
		t.Fatalf("mythos preview should keep enabled thinking: %v", m["thinking"])
	}
}

func TestR65EffortCapabilityAndLadderGating(t *testing.T) {
	cases := []struct {
		model     string
		effort    string
		wantEff   string
		wantInOut bool
	}{
		{"claude-sonnet-4-5", "high", "", false},        // sonnet 4.5 不支持 effort
		{"claude-haiku-4-5", "medium", "", false},       // haiku 4.5 不支持 effort
		{"claude-3-5-sonnet-latest", "high", "", false}, // 3.x 不支持 effort
		{"claude-opus-4-5", "low", "low", true},         // opus 4.5 支持 low/medium/high
		{"claude-opus-4-5", "max", "high", true},        // opus 4.5 的 max 向下折到 high
		{"claude-opus-4-5", "xhigh", "high", true},      // xhigh -> high
		{"claude-sonnet-4-6", "xhigh", "high", true},    // 4.6 阶梯 [low medium high max]，xhigh 向下折到 high
		{"claude-sonnet-4-6", "max", "max", true},       // 4.6 原生支持 max
		{"claude-opus-4-7", "xhigh", "xhigh", true},     // 4.7+ 支持 xhigh
		{"claude-opus-5", "max", "max", true},
		{"m", "max", "max", true}, // 未识别模型 fail-open
	}
	for _, tc := range cases {
		req := &ir.Request{
			Model:     tc.model,
			MaxTokens: 8192,
			Thinking:  &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Adaptive: true, Effort: tc.effort},
			Messages:  []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
		}
		m, _, _ := r65EncodeAnthropic(t, req)
		got, ok := r65Effort(m)
		if ok != tc.wantInOut || got != tc.wantEff {
			t.Errorf("%s effort %q: got (%q, %v), want (%q, %v) (body output_config=%v)",
				tc.model, tc.effort, got, ok, tc.wantEff, tc.wantInOut, m["output_config"])
		}
	}

	// 不支持原生 effort 且为非 adaptive enabled 思考：档位折入 budget_tokens，且 output_config 不残留空对象。
	req := &ir.Request{
		Model: "claude-sonnet-4-5", MaxTokens: 10000,
		Thinking: &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Effort: "low"},
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
	}
	m, notes, _ := r65EncodeAnthropic(t, req)
	if _, ok := r65Effort(m); ok {
		t.Fatalf("effort should be omitted on sonnet-4-5: %v", m["output_config"])
	}
	if m["output_config"] != nil {
		t.Fatalf("empty output_config should be omitted entirely: %v", m["output_config"])
	}
	budget, _ := r65ThinkingMap(m)["budget_tokens"].(float64)
	if budget != 2000 { // 0.2 * 10000
		t.Fatalf("expected low effort folded to budget 2000, got %v", budget)
	}
	if !strings.Contains(strings.Join(notes, "\n"), "replaced thinking effort") {
		t.Fatalf("expected loss note for effort fold, got %v", notes)
	}
}

func TestR65FableAnd55DisabledThinkingOmitted(t *testing.T) {
	for _, model := range []string{"claude-fable-5", "claude-mythos-5", "claude-opus-5-5", "claude-sonnet-5.5"} {
		req := &ir.Request{
			Model:     model,
			MaxTokens: 8192,
			Thinking:  &ir.ThinkingConfig{Enabled: ir.ThinkingOff()},
			Messages:  []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
		}
		m, notes, _ := r65EncodeAnthropic(t, req)
		if _, present := m["thinking"]; present {
			t.Errorf("%s: disabled thinking must be omitted on always-on model, got %v", model, m["thinking"])
		}
		if !strings.Contains(strings.Join(notes, "\n"), "dropped thinking.type disabled") {
			t.Errorf("%s: expected loss note for omitted disabled flag, got %v", model, notes)
		}
	}
	// 普通模型 disabled 保持原样。
	req := &ir.Request{
		Model: "claude-sonnet-4-5", MaxTokens: 8192,
		Thinking: &ir.ThinkingConfig{Enabled: ir.ThinkingOff()},
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
	}
	m, _, _ := r65EncodeAnthropic(t, req)
	if r65ThinkingMap(m)["type"] != "disabled" {
		t.Fatalf("sonnet-4-5 disabled should be written, got %v", m["thinking"])
	}
}
