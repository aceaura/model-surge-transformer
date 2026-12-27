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

func r76GeminiLevel(t *testing.T, model, effort string, budget int) (string, []string) {
	t.Helper()
	out, _ := codec.Outbound(codec.ProtocolGemini)
	le := out.(codec.LossyEncoder)
	req := &ir.Request{
		Model: model, MaxTokens: 65536,
		Thinking: &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Effort: effort, BudgetTokens: budget},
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
	tc := r74ThinkingCfg(m)
	if tc == nil {
		return "", notes
	}
	lv, _ := tc["thinkingLevel"].(string)
	return lv, notes
}

func TestR76GeminiThinkingLevelRungClamping(t *testing.T) {
	cases := []struct {
		model  string
		effort string
		want   string
	}{
		{"gemini-3-pro", "minimal", "low"},         // [low,high] 不含 minimal
		{"gemini-3-pro", "medium", "high"},         // low/high 等距平局向上 -> high
		{"gemini-3-pro-preview", "medium", "high"}, // 含 gemini-3-pro 子串同表
		{"gemini-3-pro", "xhigh", "high"},          // xhigh 先折 high
		{"gemini-3.1-pro", "minimal", "low"},       // 无 minimal
		{"gemini-3.1-pro", "medium", "medium"},     // 有 medium
		{"gemini-3.7-flash", "minimal", "low"},     // 3.7 无 minimal
		{"gemini-3.6-flash", "minimal", "minimal"},
		{"gemini-3.1-flash-lite-image", "medium", "high"}, // [minimal,high] medium 平局向上
		{"gemini-3.1-flash-lite-image", "low", "minimal"}, // low 距 minimal 1、距 high 2
		{"gemini-3-flash", "minimal", "minimal"},
		{"gemini-3.1-pro-preview", "medium", "medium"}, // 未特判 3.1-pro-preview 含 gemini-3.1-pro
	}
	for _, tc := range cases {
		lv, _ := r76GeminiLevel(t, tc.model, tc.effort, 0)
		if lv != tc.want {
			t.Errorf("%s effort=%s: level=%q, want %q", tc.model, tc.effort, lv, tc.want)
		}
	}
}

func TestR76GeminiClampPreservesExplicitBudgetAndReportsNotes(t *testing.T) {
	// 显式数值预算在 Gemini 3 上仍优先于 thinkingLevel（既有测试锁定）。
	lv, _ := r76GeminiLevel(t, "gemini-3-pro", "medium", 4096)
	if lv != "" {
		t.Errorf("explicit budget should use thinkingBudget, got level %q", lv)
	}
	// 夹紧注记为 info 级 rewrote（非 loss），且仅在实际夹紧时出现。
	_, notes := r76GeminiLevel(t, "gemini-3-pro", "medium", 0)
	if !strings.Contains(strings.Join(notes, "\n"), "rewrote thinking effort") {
		t.Errorf("expected rewrote note for medium->high clamp, got %v", notes)
	}
	_, notes2 := r76GeminiLevel(t, "gemini-3.1-pro", "medium", 0)
	for _, n := range notes2 {
		if strings.Contains(n, "clamped to the nearest") {
			t.Errorf("unexpected clamp note for supported medium: %v", n)
		}
	}
}
