package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r275waDecodeGemini(t *testing.T, thinkingJSON string) *ir.Request {
	t.Helper()
	in, ok := codec.Inbound(codec.ProtocolGemini)
	if !ok {
		t.Fatal("gemini inbound not registered")
	}
	body := `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"thinkingConfig":` + thinkingJSON + `}}`
	req, err := in.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("decode gemini request: %v", err)
	}
	return req
}

func r275waEncode(t *testing.T, target, model string, req *ir.Request) ([]byte, []string) {
	t.Helper()
	out, ok := codec.Outbound(target)
	if !ok {
		t.Fatalf("%s outbound not registered", target)
	}
	clone := req.Clone()
	clone.Model = model
	le, ok := out.(codec.LossyEncoder)
	if !ok {
		t.Fatalf("%s outbound not LossyEncoder", target)
	}
	b, notes, err := le.EncodeRequestLossy(clone)
	if err != nil {
		t.Fatalf("%s EncodeRequestLossy err: %v", target, err)
	}
	b2, err := out.EncodeRequest(clone)
	if err != nil {
		t.Fatalf("%s EncodeRequest err: %v", target, err)
	}
	if string(b) != string(b2) {
		t.Errorf("%s lossy and non-lossy request bytes differ:\n%s\n%s", target, b, b2)
	}
	return b, notes
}

func TestR275WAGeminiUnspecifiedThinkingLevelIR(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
	}{
		{"camel_only", `{"thinkingLevel":"THINKING_LEVEL_UNSPECIFIED"}`},
		{"snake_only", `{"thinking_level":"THINKING_LEVEL_UNSPECIFIED"}`},
		{"level_whitespace_case", `{"thinkingLevel":" thinking_level_unspecified "}`},
	} {
		req := r275waDecodeGemini(t, tc.raw)
		if req.Thinking != nil {
			t.Errorf("%s: expected nil Thinking for UNSPECIFIED-only level, got %+v", tc.name, *req.Thinking)
		}
	}

	reqB := r275waDecodeGemini(t, `{"thinkingLevel":"THINKING_LEVEL_UNSPECIFIED","thinkingBudget":1024}`)
	if reqB.Thinking == nil || reqB.Thinking.BudgetTokens != 1024 || reqB.Thinking.Effort != "" || !reqB.Thinking.On() {
		t.Errorf("unspecified+budget: expected On thinking with BudgetTokens=1024 and empty Effort, got %+v", reqB.Thinking)
	}

	reqInc := r275waDecodeGemini(t, `{"thinking_level":"THINKING_LEVEL_UNSPECIFIED","includeThoughts":true}`)
	if reqInc.Thinking == nil || !reqInc.Thinking.On() || reqInc.Thinking.Effort != "" || reqInc.Thinking.BudgetTokens != 0 {
		t.Errorf("unspecified+includeThoughts: expected On thinking with empty Effort, got %+v", reqInc.Thinking)
	}
}

func TestR275WAGeminiUnspecifiedThinkingLevelChatCrossFamily(t *testing.T) {
	req := r275waDecodeGemini(t, `{"thinkingLevel":"THINKING_LEVEL_UNSPECIFIED"}`)
	b, _ := r275waEncode(t, codec.ProtocolChatCompletions, "gpt-5", req)
	if strings.Contains(string(b), "thinking_level_unspecified") {
		t.Errorf("chat body leaks proto enum effort: %s", b)
	}
	var wire map[string]any
	if err := json.Unmarshal(b, &wire); err != nil {
		t.Fatalf("unmarshal chat body: %v", err)
	}
	if eff, ok := wire["reasoning_effort"]; ok {
		t.Errorf("reasoning_effort must be omitted for unspecified level, got %v", eff)
	}
}

func TestR275WAGeminiUnspecifiedThinkingLevelResponsesCrossFamily(t *testing.T) {
	req := r275waDecodeGemini(t, `{"thinking_level":"THINKING_LEVEL_UNSPECIFIED"}`)
	b, _ := r275waEncode(t, codec.ProtocolResponses, "gpt-5", req)
	if strings.Contains(string(b), "thinking_level_unspecified") {
		t.Errorf("responses body leaks proto enum effort: %s", b)
	}
	var wire map[string]any
	if err := json.Unmarshal(b, &wire); err != nil {
		t.Fatalf("unmarshal responses body: %v", err)
	}
	if r, ok := wire["reasoning"].(map[string]any); ok {
		if eff, has := r["effort"]; has {
			t.Errorf("reasoning.effort must be omitted for unspecified level, got %v", eff)
		}
	}
}

func TestR275WAGeminiThinkingLevelValidEffortControl(t *testing.T) {
	for _, lvl := range []string{"LOW", "low", " MEDIUM "} {
		req := r275waDecodeGemini(t, `{"thinkingLevel":"`+lvl+`"}`)
		if req.Thinking == nil || !req.Thinking.On() {
			t.Fatalf("thinkingLevel %q should enable thinking, got %+v", lvl, req.Thinking)
		}
		b, _ := r275waEncode(t, codec.ProtocolChatCompletions, "gpt-5", req)
		var wire map[string]any
		if err := json.Unmarshal(b, &wire); err != nil {
			t.Fatalf("unmarshal chat body: %v", err)
		}
		got, _ := wire["reasoning_effort"].(string)
		want := strings.ToLower(strings.TrimSpace(lvl))
		if got != want {
			t.Errorf("reasoning_effort for %q = %q, want %q", lvl, got, want)
		}
	}
}

func TestR275WAGeminiThinkingBudgetAndOffControl(t *testing.T) {
	off := r275waDecodeGemini(t, `{"thinkingBudget":0,"thinkingLevel":"THINKING_LEVEL_UNSPECIFIED"}`)
	if off.Thinking == nil || !off.Thinking.Off() {
		t.Errorf("thinkingBudget 0 must still win over unspecified level: %+v", off.Thinking)
	}
	bud := r275waDecodeGemini(t, `{"thinkingBudget":2048}`)
	if bud.Thinking == nil || bud.Thinking.BudgetTokens != 2048 || bud.Thinking.Effort != "" {
		t.Errorf("thinkingBudget 2048 decode mismatch: %+v", bud.Thinking)
	}
	inc := r275waDecodeGemini(t, `{"includeThoughts":true}`)
	if inc.Thinking == nil || !inc.Thinking.On() || inc.Thinking.Effort != "" {
		t.Errorf("includeThoughts-only decode mismatch: %+v", inc.Thinking)
	}
}
