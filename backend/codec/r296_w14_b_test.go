package codec_test

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r296vbEncodeThinking(t *testing.T, outProto, model, effort string, maxTokens, budget int) map[string]any {
	t.Helper()
	req := &ir.Request{
		Model:     model,
		MaxTokens: maxTokens,
		Thinking:  &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Effort: effort, BudgetTokens: budget},
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{
			{Type: ir.BlockText, Text: "solve"},
		}}},
	}
	oc, ok := codec.Outbound(outProto)
	if !ok {
		t.Fatalf("outbound %s missing", outProto)
	}
	body, _, err := oc.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy %s: %v", outProto, err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestR296VBXhighEffortBudgetFoldsToHighTier(t *testing.T) {
	// Anthropic enabled budget synthesis (non-adaptive fallback for model m).
	am := r296vbEncodeThinking(t, codec.ProtocolAnthropic, "m", "xhigh", 20000, 0)
	th := am["thinking"].(map[string]any)
	gotAB := int(th["budget_tokens"].(float64))
	if gotAB != 16000 {
		t.Errorf("anthropic xhigh budget_tokens = %d, want 16000 (0.8*max_tokens, same tier as high)", gotAB)
	}
	if oc, ok := am["output_config"].(map[string]any); !ok || oc["effort"] != "xhigh" {
		t.Errorf("anthropic output_config.effort should stay xhigh: %v", am["output_config"])
	}

	// Gemini 2.5 numeric thinkingBudget synthesis (xhigh maps to high level elsewhere).
	gm := r296vbEncodeThinking(t, codec.ProtocolGemini, "gemini-2.5-flash", "xhigh", 65536, 0)
	gc := gm["generationConfig"].(map[string]any)
	gtc := gc["thinkingConfig"].(map[string]any)
	gotGB := int(gtc["thinkingBudget"].(float64))
	if gotGB != 24576 {
		t.Errorf("gemini-2.5 xhigh thinkingBudget = %d, want 24576 (high tier budget)", gotGB)
	}
}

func TestR296VBPositiveOtherEffortsAndExplicitBudgetUnchanged(t *testing.T) {
	for _, c := range []struct {
		effort string
		max    int
		want   int
	}{
		{"low", 20000, 4000},
		{"minimal", 20000, 4000},
		{"medium", 20000, 10000},
		{"", 20000, 10000},
		{"high", 20000, 16000},
		{"max", 20000, 16000},
		{"low", 2000, 1024},
	} {
		m := r296vbEncodeThinking(t, codec.ProtocolAnthropic, "m", c.effort, c.max, 0)
		got := int(m["thinking"].(map[string]any)["budget_tokens"].(float64))
		if got != c.want {
			t.Errorf("anthropic effort=%q max=%d budget_tokens = %d, want %d", c.effort, c.max, got, c.want)
		}
	}

	for _, c := range []struct {
		effort string
		want   int
	}{
		{"low", 2048},
		{"minimal", 2048},
		{"medium", 8192},
		{"high", 24576},
		{"max", 24576},
	} {
		m := r296vbEncodeThinking(t, codec.ProtocolGemini, "gemini-2.5-flash", c.effort, 65536, 0)
		got := int(m["generationConfig"].(map[string]any)["thinkingConfig"].(map[string]any)["thinkingBudget"].(float64))
		if got != c.want {
			t.Errorf("gemini effort=%q thinkingBudget = %d, want %d", c.effort, got, c.want)
		}
	}

	// Explicit budget must still win over effort synthesis on both targets.
	em := r296vbEncodeThinking(t, codec.ProtocolAnthropic, "m", "xhigh", 20000, 3000)
	if got := int(em["thinking"].(map[string]any)["budget_tokens"].(float64)); got != 3000 {
		t.Errorf("explicit anthropic budget overwritten: got %d want 3000", got)
	}
	eg := r296vbEncodeThinking(t, codec.ProtocolGemini, "gemini-2.5-flash", "xhigh", 65536, 5000)
	if got := int(eg["generationConfig"].(map[string]any)["thinkingConfig"].(map[string]any)["thinkingBudget"].(float64)); got != 5000 {
		t.Errorf("explicit gemini budget overwritten: got %d want 5000", got)
	}
}
