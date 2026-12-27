package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func tbfReq(maxTokens int, th *ir.ThinkingConfig) *ir.Request {
	return &ir.Request{
		Model:     "m",
		MaxTokens: maxTokens,
		Messages: []ir.Message{{Role: ir.RoleUser,
			Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
		Thinking: th,
	}
}

func tbfEncodeAnthropic(t *testing.T, req *ir.Request) (map[string]any, []string) {
	t.Helper()
	oc, ok := codec.Outbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("anthropic outbound not registered")
	}
	body, notes, err := oc.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("anthropic encode: %v", err)
	}
	var w map[string]any
	if err := json.Unmarshal(body, &w); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return w, notes
}

// TestExplicitThinkingBudgetMin1024 钉住 F-03 PoC：显式 budget_tokens=500
// 不得在 Anthropic 出站原样发出（上游必 400）。空间足够时抬到下限并给出
// 改写说明；空间不足时关闭 thinking 并报有损。
func TestExplicitThinkingBudgetMin1024(t *testing.T) {
	// 空间充足：抬到 1024 且小于 max_tokens。
	w, notes := tbfEncodeAnthropic(t, tbfReq(4096, &ir.ThinkingConfig{
		Enabled: ir.ThinkingOn(), BudgetTokens: 500,
	}))
	th, _ := w["thinking"].(map[string]any)
	if th == nil || th["type"] != "enabled" || th["budget_tokens"] != float64(1024) {
		t.Fatalf("expected budget_tokens raised to 1024, got %v (body %v)", th, w)
	}
	if !strings.Contains(strings.Join(notes, "|"), "thinking.budget_tokens") {
		t.Fatalf("budget clamp must emit a note, got %v", notes)
	}

	// max_tokens 仅够 1024 本身（预算必须严格小于 max_tokens）：关思考保请求。
	w2, notes2 := tbfEncodeAnthropic(t, tbfReq(1024, &ir.ThinkingConfig{
		Enabled: ir.ThinkingOn(), BudgetTokens: 500,
	}))
	th2, _ := w2["thinking"].(map[string]any)
	if th2 != nil && th2["type"] == "enabled" {
		t.Fatalf("insufficient max_tokens must not emit enabled thinking: %v", w2)
	}
	if !strings.Contains(strings.Join(notes2, "|"), "dropped thinking") {
		t.Fatalf("disabling thinking must emit a loss note, got %v", notes2)
	}

	// 协议无下限（Gemini MinThinkingBudget=0）时显式小预算不被误抬。
	ocg, _ := codec.Outbound(codec.ProtocolGemini)
	gbody, _, err := ocg.(codec.LossyEncoder).EncodeRequestLossy(tbfReq(4096, &ir.ThinkingConfig{
		Enabled: ir.ThinkingOn(), BudgetTokens: 500,
	}))
	if err != nil {
		t.Fatalf("gemini encode: %v", err)
	}
	if !strings.Contains(string(gbody), `"thinkingBudget":500`) {
		t.Fatalf("gemini explicit 500 budget must stay 500: %s", gbody)
	}
}

// TestGeminiAutoBudgetPreserved 钉住 Gemini thinkingBudget=-1 自动档：
// 入站解码出 BudgetTokens=-1，出站 Gemini 必须原样写回 -1，不被 effort 折掉；
// 跨到 Anthropic 时 -1 非法，由 Anthropic 编码器折算为合法正预算。
func TestGeminiAutoBudgetPreserved(t *testing.T) {
	gin, ok := codec.Inbound(codec.ProtocolGemini)
	if !ok {
		t.Fatal("gemini inbound not registered")
	}
	r, err := gin.DecodeRequest([]byte(`{
		"model":"m",
		"generationConfig":{"thinkingConfig":{"thinkingBudget":-1}},
		"contents":[{"role":"user","parts":[{"text":"hi"}]}]
	}`))
	if err != nil {
		t.Fatalf("gemini decode: %v", err)
	}
	if r.Thinking == nil || r.Thinking.BudgetTokens != -1 {
		t.Fatalf("decoded thinking = %+v, want budget -1", r.Thinking)
	}
	gout, ok := codec.Outbound(codec.ProtocolGemini)
	if !ok {
		t.Fatal("gemini outbound not registered")
	}
	gbody, _, err := gout.(codec.LossyEncoder).EncodeRequestLossy(r)
	if err != nil {
		t.Fatalf("gemini re-encode: %v", err)
	}
	if !strings.Contains(string(gbody), `"thinkingBudget":-1`) {
		t.Fatalf("gemini -1 auto budget clobbered: %s", gbody)
	}

	aw, _ := tbfEncodeAnthropic(t, tbfReq(8192, &ir.ThinkingConfig{
		Enabled: ir.ThinkingOn(), BudgetTokens: -1, Effort: "low",
	}))
	ath, _ := aw["thinking"].(map[string]any)
	if ath == nil || ath["budget_tokens"] == nil || ath["budget_tokens"].(float64) < 1024 {
		t.Fatalf("anthropic must map -1 auto budget to a valid positive budget: %v", ath)
	}
}

// TestGeminiEffortBudgetLeavesAnswerHeadroom 钉住 Gemini effort→budget 折算
// 不再把 high/max 直接折成整个 maxOutputTokens（正文 0 token 陷阱）。
func TestGeminiEffortBudgetLeavesAnswerHeadroom(t *testing.T) {
	gout, _ := codec.Outbound(codec.ProtocolGemini)
	for _, eff := range []string{"low", "medium", "high", "max", ""} {
		for _, maxTok := range []int{0, 1024, 4096, 32768} {
			body, _, err := gout.(codec.LossyEncoder).EncodeRequestLossy(tbfReq(maxTok, &ir.ThinkingConfig{
				Enabled: ir.ThinkingOn(), Effort: eff,
			}))
			if err != nil {
				t.Fatalf("encode eff=%q max=%d: %v", eff, maxTok, err)
			}
			var w struct {
				GenerationConfig struct {
					MaxOutputTokens *int `json:"maxOutputTokens"`
					ThinkingConfig  struct {
						ThinkingBudget *int `json:"thinkingBudget"`
					} `json:"thinkingConfig"`
				} `json:"generationConfig"`
			}
			if err := json.Unmarshal(body, &w); err != nil {
				t.Fatal(err)
			}
			b := w.GenerationConfig.ThinkingConfig.ThinkingBudget
			if b == nil || *b <= 0 {
				t.Fatalf("eff=%q max=%d: expected positive budget, body=%s", eff, maxTok, body)
			}
			if maxTok > 0 && *b >= maxTok {
				t.Fatalf("eff=%q max=%d: budget %d leaves no answer headroom: %s", eff, maxTok, *b, body)
			}
		}
	}
}
