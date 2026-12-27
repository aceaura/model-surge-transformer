package codec_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR145ForcedToolChoiceDroppedOn56And52Models(t *testing.T) {
	models := []string{
		"claude-sonnet-5-6", "claude-sonnet-5.6", "anthropic/claude-sonnet-5-6",
		"claude-opus-5-6", "claude-opus-5.6",
		"claude-fable-5-2", "claude-fable-5.2", "claude-mythos-5-2", "claude-mythos-5.2",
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
			for _, mode := range []ir.ToolChoiceMode{ir.ToolChoiceAuto, ir.ToolChoiceNone} {
				m, notes := r80EncodeToolChoice(t, proto, model, &ir.ToolChoice{Mode: mode}, nil)
				if m["tool_choice"] == nil {
					t.Errorf("%s %s mode=%s: non-forced tool_choice should survive", proto, model, mode)
				}
				if strings.Contains(strings.Join(notes, "\n"), "dropped tool_choice") {
					t.Errorf("%s %s mode=%s: unexpected drop note: %v", proto, model, mode, notes)
				}
			}
		}
	}
	th := &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Effort: "high"}
	m, notes := r80EncodeToolChoice(t, codec.ProtocolAnthropic, "claude-sonnet-5-6", &ir.ToolChoice{Mode: ir.ToolChoiceAny}, th)
	if _, has := m["tool_choice"]; has {
		t.Errorf("forced tool_choice should be omitted, got %v", m["tool_choice"])
	}
	tw, ok := m["thinking"].(map[string]any)
	if !ok || tw["type"] == "disabled" {
		t.Errorf("thinking should remain enabled after dropping forced tool_choice: got %v notes=%v", m["thinking"], notes)
	}
}
