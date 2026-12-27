package gemini

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestGeminiThinkingLevelEncodeByModelGeneration(t *testing.T) {
	cases := []struct {
		name       string
		model      string
		effort     string
		budget     int
		wantLevel  string
		wantBudget *int
	}{
		{name: "gemini3 low native level", model: "gemini-3-pro-preview", effort: "low", wantLevel: "low"},
		{name: "gemini3 minimal native level", model: "gemini-3-flash", effort: "minimal", wantLevel: "minimal"},
		{name: "gemini3.1 medium native level", model: "gemini-3.1-pro", effort: "medium", wantLevel: "medium"},
		{name: "gemini3 xhigh folds to high", model: "gemini-3-pro", effort: "xhigh", wantLevel: "high"},
		{name: "gemini3 max folds to high", model: "google/gemini-3-pro", effort: "max", wantLevel: "high"},
		{name: "gemini3 explicit numeric budget wins", model: "gemini-3-pro", effort: "low", budget: 4096, wantBudget: intPtr(4096)},
		{name: "gemini2.5 keeps budget", model: "gemini-2.5-pro", effort: "high", wantBudget: intPtr(24576)},
		{name: "non-versioned model keeps budget", model: "m", effort: "low", wantBudget: intPtr(2048)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := &ir.Request{
				Model: tc.model,
				Thinking: &ir.ThinkingConfig{
					Enabled: ir.ThinkingOn(), Effort: tc.effort, BudgetTokens: tc.budget,
				},
				Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
			}
			body, err := EncodeRequest(req)
			if err != nil {
				t.Fatal(err)
			}
			var raw struct {
				GenerationConfig struct {
					ThinkingConfig map[string]json.RawMessage `json:"thinkingConfig"`
				} `json:"generationConfig"`
			}
			if err := json.Unmarshal(body, &raw); err != nil {
				t.Fatal(err)
			}
			tcMap := raw.GenerationConfig.ThinkingConfig
			var gotLevel string
			if lv, ok := tcMap["thinkingLevel"]; ok {
				_ = json.Unmarshal(lv, &gotLevel)
			}
			if gotLevel != tc.wantLevel {
				t.Fatalf("thinkingLevel = %q, want %q (raw=%v)", gotLevel, tc.wantLevel, tcMap)
			}
			bRaw, hasBudget := tcMap["thinkingBudget"]
			if tc.wantBudget == nil {
				if hasBudget {
					t.Fatalf("thinkingBudget should be omitted, got %s", bRaw)
				}
			} else {
				if !hasBudget {
					t.Fatalf("thinkingBudget missing, tcMap=%v", tcMap)
				}
				var gb int
				if err := json.Unmarshal(bRaw, &gb); err != nil || gb != *tc.wantBudget {
					t.Fatalf("thinkingBudget = %s (err=%v), want %d", bRaw, err, *tc.wantBudget)
				}
			}
		})
	}
}

func intPtr(n int) *int { return &n }

func TestGeminiInboundDecodeThinkingLevelCamelAndSnake(t *testing.T) {
	for _, tc := range []struct {
		rawCfg  string
		wantEff string
	}{
		{`{"thinkingConfig":{"thinkingLevel":"HIGH"}}`, "high"},
		{`{"thinkingConfig":{"thinking_level":"minimal"}}`, "minimal"},
		{`{"thinkingConfig":{"thinking_level":"medium","include_thoughts":true}}`, "medium"},
		{`{"thinkingConfig":{"thinkingBudget":0,"thinkingLevel":"low"}}`, ""}, // budget 0 explicit off wins
	} {
		body := `{"model":"gemini-3-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":` + tc.rawCfg + `}`
		req, err := inboundCodec{}.DecodeRequest([]byte(body))
		if err != nil {
			t.Fatalf("DecodeRequest %s: %v", tc.rawCfg, err)
		}
		if tc.wantEff == "" {
			if req.Thinking == nil || req.Thinking.On() {
				t.Fatalf("expected thinking off for %s, got %+v", tc.rawCfg, req.Thinking)
			}
			continue
		}
		if req.Thinking == nil || !req.Thinking.On() || req.Thinking.Effort != tc.wantEff {
			t.Fatalf("thinkingEffort for %s = %+v, want Effort=%q", tc.rawCfg, req.Thinking, tc.wantEff)
		}
	}
}
