package codec_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r75ReasoningMap(t *testing.T, model string, tok *ir.ThinkingConfig) (map[string]any, map[string]any, []string) {
	t.Helper()
	out, ok := codec.Outbound(codec.ProtocolResponses)
	if !ok {
		t.Fatal("no responses outbound")
	}
	req := &ir.Request{
		Model: model, MaxTokens: 4096, Thinking: tok,
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
	}
	le := out.(codec.LossyEncoder)
	b, notes, err := le.EncodeRequestLossy(req)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := out.EncodeRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(plain, b) {
		t.Fatalf("EncodeRequest and EncodeRequestLossy differ:\n%s\n%s", plain, b)
	}
	if string(req.Thinking.Context) != string(tok.Context) {
		t.Fatal("caller Thinking.Context mutated")
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	r, _ := m["reasoning"].(map[string]any)
	return r, m, notes
}

func TestR75AllTurnsDroppedOnOlderOpenAIModels(t *testing.T) {
	for _, model := range []string{"gpt-5", "gpt-5-pro", "gpt-5.1", "gpt-5.2", "gpt-5.3", "o1", "o3", "o4-mini", "openai/gpt-5.2"} {
		r, _, notes := r75ReasoningMap(t, model, &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Effort: "high", Context: json.RawMessage(`"all_turns"`)})
		if r == nil {
			t.Fatalf("%s: missing reasoning object", model)
		}
		if _, has := r["context"]; has {
			t.Errorf("%s: all_turns context should be dropped, got %v", model, r)
		}
		if r["effort"] != "high" {
			t.Errorf("%s: effort must survive context drop, got %v", model, r)
		}
		if !strings.Contains(strings.Join(notes, "\n"), "dropped reasoning context") {
			t.Errorf("%s: expected dropped reasoning context note, got %v", model, notes)
		}
	}
}

func TestR75AllTurnsKeptOnSupportedModels(t *testing.T) {
	for _, model := range []string{"gpt-5.4", "gpt-5.5", "gpt-5.5-pro", "gpt-5.6", "gpt-6"} {
		r, _, notes := r75ReasoningMap(t, model, &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Effort: "high", Context: json.RawMessage(`"all_turns"`)})
		if r == nil || r["context"] != "all_turns" {
			t.Errorf("%s: all_turns should be kept, got %v", model, r)
		}
		if strings.Contains(strings.Join(notes, "\n"), "dropped reasoning context") {
			t.Errorf("%s: unexpected drop note %v", model, notes)
		}
	}
}

func TestR75BaseContextsKeptAndNonOpenAIUntouched(t *testing.T) {
	for _, model := range []string{"o3", "gpt-5.1", "gpt-5.4"} {
		for _, ctx := range []string{`"auto"`, `"current_turn"`} {
			r, _, _ := r75ReasoningMap(t, model, &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Effort: "medium", Context: json.RawMessage(ctx)})
			if r == nil || r["context"] == nil {
				t.Errorf("%s: %s should be kept, got %v", model, ctx, r)
			}
		}
	}
	// 第三方或未识别模型保持原样透传（与既有 reasoningparams_test 一致）。
	r, _, _ := r75ReasoningMap(t, "native", &ir.ThinkingConfig{Context: json.RawMessage(`"all_turns"`)})
	if r == nil || r["context"] != "all_turns" {
		t.Errorf("non-OpenAI model context should be untouched, got %v", r)
	}
	// 只剩 context 且无 effort/summary 的旧模型：context 被丢后 reasoning 也不应剩空壳。
	r, m, _ := r75ReasoningMap(t, "o3", &ir.ThinkingConfig{Context: json.RawMessage(`"all_turns"`)})
	_ = r
	if v, ok := m["reasoning"]; ok && v != nil {
		t.Errorf("empty reasoning object should be omitted, got %v", v)
	}
}
