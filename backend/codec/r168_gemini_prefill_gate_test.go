package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r168GeminiContents(t *testing.T, model string, msgs []ir.Message) ([]map[string]any, []string) {
	t.Helper()
	oc, ok := codec.Outbound(codec.ProtocolGemini)
	if !ok {
		t.Fatal("gemini outbound missing")
	}
	req := &ir.Request{Model: model, MaxTokens: 1024, Messages: msgs}
	le, ok := oc.(codec.LossyEncoder)
	if !ok {
		t.Fatal("gemini outbound is not LossyEncoder")
	}
	body, notes, err := le.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("unmarshal body: %v", err)
	}
	rawContents, _ := m["contents"].([]any)
	var contents []map[string]any
	for _, c := range rawContents {
		if cm, ok := c.(map[string]any); ok {
			contents = append(contents, cm)
		}
	}
	return contents, notes
}

func r168PrefillMsgs() []ir.Message {
	return []ir.Message{
		{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "Return JSON"}}},
		{Role: ir.RoleAssistant, Content: []ir.Block{{Type: ir.BlockText, Text: "Here is the JSON: {"}}},
	}
}

func TestGeminiPrefillRejectedModelsTrimTrailingModelTurn(t *testing.T) {
	for _, model := range []string{
		"gemini-3.5-flash-lite", "gemini-3.1-flash", "gemini-4-hydrogen",
		"gemini-helium", "models/gemini-3.5-flash-lite",
	} {
		contents, notes := r168GeminiContents(t, model, r168PrefillMsgs())
		if len(contents) != 1 || contents[0]["role"] != "user" {
			t.Errorf("%s: trailing model turn must be trimmed, got contents=%v", model, contents)
		}
		if !strings.Contains(strings.Join(notes, "\n"), "dropped assistant prefill") {
			t.Errorf("%s: expected dropped assistant prefill loss note, got %v", model, notes)
		}
	}
}

func TestGeminiPrefillAllowedModelsKeepTrailingModelTurn(t *testing.T) {
	for _, model := range []string{"gemini-3.5-flash", "gemini-2.5-flash", "gemini-3-pro", "m", "gemini-test"} {
		contents, notes := r168GeminiContents(t, model, r168PrefillMsgs())
		if len(contents) != 2 || contents[len(contents)-1]["role"] != "model" {
			t.Errorf("%s: trailing model turn must be preserved, got contents=%v", model, contents)
		}
		if strings.Contains(strings.Join(notes, "\n"), "assistant prefill") {
			t.Errorf("%s: unexpected prefill note: %v", model, notes)
		}
	}
}

func TestGeminiPrefillGateNeverEmptiesContents(t *testing.T) {
	onlyAssistant := []ir.Message{
		{Role: ir.RoleAssistant, Content: []ir.Block{{Type: ir.BlockText, Text: "prefill only"}}},
	}
	contents, _ := r168GeminiContents(t, "gemini-3.5-flash-lite", onlyAssistant)
	if len(contents) == 0 || contents[len(contents)-1]["role"] != "user" {
		t.Errorf("all-assistant history trimmed empty must refill minimal user turn, got %v", contents)
	}
}
