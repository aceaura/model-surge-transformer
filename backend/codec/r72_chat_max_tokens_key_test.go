package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR72ChatReasoningModelsUseMaxCompletionTokensKey(t *testing.T) {
	out, _ := codec.Outbound(codec.ProtocolChatCompletions)
	for _, model := range []string{"o1", "o3-mini", "o4-mini", "gpt-5", "gpt-5.2", "gpt-5.2-pro", "gpt-6", "openai/gpt-5.4"} {
		req := &ir.Request{
			Model: model, MaxTokens: 3072, MaxCompletionKey: false,
			Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
		}
		b1, notes, err := out.(codec.LossyEncoder).EncodeRequestLossy(req)
		if err != nil {
			t.Fatal(err)
		}
		b2, err := out.EncodeRequest(req)
		if err != nil || string(b1) != string(b2) {
			t.Fatalf("EncodeRequest mismatch for %s: %v", model, err)
		}
		var m map[string]any
		_ = json.Unmarshal(b1, &m)
		if _, ok := m["max_tokens"]; ok {
			t.Errorf("%s: max_tokens must be omitted, got %s", model, b1)
		}
		if m["max_completion_tokens"] != float64(3072) {
			t.Errorf("%s: max_completion_tokens should be 3072, got %v", model, m["max_completion_tokens"])
		}
		if !strings.Contains(strings.Join(notes, "\n"), "rewrote max_tokens") {
			t.Errorf("%s: expected rewrite note, got %v", model, notes)
		}
		if req.MaxCompletionKey {
			t.Errorf("caller MaxCompletionKey mutated for %s", model)
		}
	}

	// 非推理模型保留旧键形状。
	for _, model := range []string{"gpt-4o", "gpt-4.1", "deepseek-chat", "m"} {
		req := &ir.Request{
			Model: model, MaxTokens: 30,
			Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
		}
		b, _, err := out.(codec.LossyEncoder).EncodeRequestLossy(req)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), `"max_tokens":30`) || strings.Contains(string(b), "max_completion_tokens") {
			t.Errorf("%s: legacy max_tokens shape should be kept, got %s", model, b)
		}
	}
}
