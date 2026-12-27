package gemini

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestGemini25ThinkingBudgetModelRangeClamped(t *testing.T) {
	cases := []struct {
		model  string
		budget int
		want   int
	}{
		{"gemini-2.5-flash", 30000, 24576},
		{"gemini-2.5-pro", 100, 128},
		{"gemini-2.5-pro", 64, 128},
		{"gemini-2.5-pro", 40000, 32768},
		{"gemini-2.5-flash-lite", 100, 512},
		{"gemini-2.5-flash-lite", 30000, 24576},
		{"models/gemini-2.5-flash-preview-05-20", 30000, 24576},
		{"gemini-2.5-flash", 500, 500},
		{"gemini-2.5-pro", -1, -1},
		{"m", 30000, 30000},
	}
	for _, tc := range cases {
		req := &ir.Request{
			Model:    tc.model,
			MaxTokens: 32768,
			Thinking: &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), BudgetTokens: tc.budget},
		}
		b, err := EncodeRequest(req)
		if err != nil {
			t.Fatalf("EncodeRequest(%s): %v", tc.model, err)
		}
		var w struct {
			GenerationConfig struct {
				ThinkingConfig struct {
					ThinkingBudget *int `json:"thinkingBudget"`
				} `json:"thinkingConfig"`
			} `json:"generationConfig"`
		}
		if err := json.Unmarshal(b, &w); err != nil {
			t.Fatal(err)
		}
		got := -999
		if w.GenerationConfig.ThinkingConfig.ThinkingBudget != nil {
			got = *w.GenerationConfig.ThinkingConfig.ThinkingBudget
		}
		if got != tc.want {
			t.Errorf("model %s budget %d: got thinkingBudget=%d, want %d", tc.model, tc.budget, got, tc.want)
		}
	}
}
