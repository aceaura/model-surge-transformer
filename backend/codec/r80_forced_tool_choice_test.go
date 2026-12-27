package codec_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r80EncodeToolChoice(t *testing.T, proto string, model string, tc *ir.ToolChoice, thinking *ir.ThinkingConfig) (map[string]any, []string) {
	t.Helper()
	out, ok := codec.Outbound(proto)
	if !ok {
		t.Fatalf("no outbound codec for %s", proto)
	}
	req := &ir.Request{
		Model:      model,
		MaxTokens:  8192,
		ToolChoice: tc,
		Thinking:   thinking,
		Tools: []ir.Tool{{
			Name:   "get_weather",
			Schema: `{"type":"object","properties":{"city":{"type":"string"}}}`,
		}},
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "weather?"}}}},
	}
	b, notes, err := out.(codec.LossyEncoder).EncodeRequestLossy(req)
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
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m, notes
}

func TestR80ForcedToolChoiceDroppedOnRejectingModels(t *testing.T) {
	models := []string{
		"claude-fable-5-1", "claude-fable-5.1", "anthropic/claude-fable-5-1",
		"claude-mythos-5-1", "claude-mythos-5.1",
		"claude-opus-5-5", "claude-opus-5.5", "ANTHROPIC/CLAUDE-OPUS-5-5",
	}
	protos := []string{codec.ProtocolAnthropic, codec.ProtocolChatCompletions, codec.ProtocolResponses}
	for _, model := range models {
		for _, proto := range protos {
			for _, tc := range []*ir.ToolChoice{
				{Mode: ir.ToolChoiceAny},
				{Mode: ir.ToolChoiceTool, Name: "get_weather"},
			} {
				origName := tc.Name
				m, notes := r80EncodeToolChoice(t, proto, model, tc, nil)
				if _, has := m["tool_choice"]; has {
					t.Errorf("%s %s mode=%s: tool_choice still written: %v", proto, model, tc.Mode, m["tool_choice"])
				}
				if !strings.Contains(strings.Join(notes, "\n"), "dropped tool_choice") {
					t.Errorf("%s %s mode=%s: expected dropped tool_choice note, got %v", proto, model, tc.Mode, notes)
				}
				if tc.Name != origName {
					t.Errorf("caller tool_choice mutated: name=%q", tc.Name)
				}
			}
		}
	}
}

func TestR80ForcedToolChoiceKeepsThinkingAndNonForcedModes(t *testing.T) {
	protos := []string{codec.ProtocolAnthropic, codec.ProtocolChatCompletions, codec.ProtocolResponses}
	for _, proto := range protos {
		for _, mode := range []ir.ToolChoiceMode{ir.ToolChoiceAuto, ir.ToolChoiceNone} {
			m, notes := r80EncodeToolChoice(t, proto, "claude-fable-5-1", &ir.ToolChoice{Mode: mode}, nil)
			if m["tool_choice"] == nil {
				t.Errorf("%s mode=%s: non-forced tool_choice should survive", proto, mode)
			}
			if strings.Contains(strings.Join(notes, "\n"), "dropped tool_choice") {
				t.Errorf("%s mode=%s: unexpected drop note: %v", proto, mode, notes)
			}
		}
	}
	// 开启思考时不得为了强制工具把 thinking 关掉（Fable/Mythos 拒 disabled）。
	th := &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Effort: "high"}
	m, notes := r80EncodeToolChoice(t, codec.ProtocolAnthropic, "claude-opus-5-5", &ir.ToolChoice{Mode: ir.ToolChoiceAny}, th)
	if _, has := m["tool_choice"]; has {
		t.Errorf("forced tool_choice should be omitted, got %v", m["tool_choice"])
	}
	tw, ok := m["thinking"].(map[string]any)
	if !ok || tw["type"] == "disabled" {
		t.Errorf("thinking should remain enabled (not disabled) after dropping forced tool_choice: got %v notes=%v", m["thinking"], notes)
	}
}

func TestR80OtherModelsKeepForcedToolChoice(t *testing.T) {
	for _, model := range []string{"claude-fable-5", "claude-mythos-preview", "claude-opus-5-1", "claude-sonnet-5-5", "gpt-5", "m"} {
		for _, proto := range []string{codec.ProtocolAnthropic, codec.ProtocolChatCompletions, codec.ProtocolResponses} {
			m, _ := r80EncodeToolChoice(t, proto, model, &ir.ToolChoice{Mode: ir.ToolChoiceAny}, nil)
			if m["tool_choice"] == nil {
				t.Errorf("%s %s: forced tool_choice should be preserved", proto, model)
			}
		}
	}
}
