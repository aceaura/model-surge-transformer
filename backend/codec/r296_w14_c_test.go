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
)

func r296vcEncodeFromResponses(t *testing.T, raw string, outProto string) map[string]any {
	t.Helper()
	ic, ok := codec.Inbound(codec.ProtocolResponses)
	if !ok {
		t.Fatal("responses inbound missing")
	}
	req, err := ic.DecodeRequest([]byte(raw))
	if err != nil {
		t.Fatalf("DecodeRequest responses: %v", err)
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

func r296vcAssertForbidsToolCalls(t *testing.T, label string, m map[string]any, outProto string) {
	t.Helper()
	switch outProto {
	case codec.ProtocolAnthropic:
		tc, ok := m["tool_choice"].(map[string]any)
		if !ok || tc["type"] != "none" {
			t.Errorf("%s -> anthropic tool_choice = %v, want type=none (must not call excluded function tools)", label, m["tool_choice"])
		}
	case codec.ProtocolChatCompletions, codec.ProtocolResponses:
		if tc, _ := m["tool_choice"].(string); tc != "none" {
			t.Errorf("%s -> %s tool_choice = %v, want \"none\" (must not call excluded function tools)", label, outProto, m["tool_choice"])
		}
	case codec.ProtocolGemini:
		tcfg, _ := m["toolConfig"].(map[string]any)
		fcfg, _ := tcfg["functionCallingConfig"].(map[string]any)
		if fcfg == nil || fcfg["mode"] != "NONE" {
			t.Errorf("%s -> gemini toolConfig = %v, want mode=NONE", label, m["toolConfig"])
		}
	}
}

func TestR296VCNonFunctionAllowlistDoesNotBecomeForceAll(t *testing.T) {
	for _, mode := range []string{"required", "auto"} {
		raw := `{"model":"gpt-4o","input":"hi","tools":[` +
			`{"type":"function","name":"send_email","parameters":{"type":"object"}},` +
			`{"type":"function","name":"get_weather","parameters":{"type":"object"}}],` +
			`"tool_choice":{"type":"allowed_tools","mode":"` + mode + `","tools":[{"type":"mcp","server_label":"deepwiki"}]}}`
		for _, outProto := range []string{codec.ProtocolAnthropic, codec.ProtocolChatCompletions, codec.ProtocolResponses, codec.ProtocolGemini} {
			m := r296vcEncodeFromResponses(t, raw, outProto)
			r296vcAssertForbidsToolCalls(t, "mcp-only mode="+mode, m, outProto)
		}
	}
}

func TestR296VCMcpSelectorNameIsNotFunctionAllowlistName(t *testing.T) {
	raw := `{"model":"gpt-4o","input":"hi","tools":[` +
		`{"type":"function","name":"send_email","parameters":{"type":"object"}},` +
		`{"type":"function","name":"get_weather","parameters":{"type":"object"}}],` +
		`"tool_choice":{"type":"allowed_tools","mode":"required","tools":[{"type":"mcp","server_label":"s","name":"send_email"}]}}`

	ic, _ := codec.Inbound(codec.ProtocolResponses)
	req, err := ic.DecodeRequest([]byte(raw))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(req.ToolChoice.AllowedTools) != 0 {
		t.Errorf("MCP selector name leaked into function AllowedTools: %v", req.ToolChoice.AllowedTools)
	}

	for _, outProto := range []string{codec.ProtocolAnthropic, codec.ProtocolChatCompletions, codec.ProtocolResponses, codec.ProtocolGemini} {
		m := r296vcEncodeFromResponses(t, raw, outProto)
		r296vcAssertForbidsToolCalls(t, "mcp-with-name", m, outProto)
		// Also must not narrow function tools down to send_email and force it.
		if outProto == codec.ProtocolChatCompletions {
			tools := m["tools"].([]any)
			b, _ := json.Marshal(tools)
			if strings.Contains(string(b), "send_email") && m["tool_choice"] != "none" {
				t.Errorf("excluded function send_email is force-called: %v", m)
			}
		}
	}
}

func TestR296VCPositiveFunctionAllowlistStillNarrowsAndRequires(t *testing.T) {
	raw := `{"model":"gpt-4o","input":"hi","tools":[` +
		`{"type":"function","name":"send_email","parameters":{"type":"object"}},` +
		`{"type":"function","name":"get_weather","parameters":{"type":"object"}}],` +
		`"tool_choice":{"type":"allowed_tools","mode":"required","tools":[{"type":"function","name":"get_weather"}]}}`

	cm := r296vcEncodeFromResponses(t, raw, codec.ProtocolChatCompletions)
	if cm["tool_choice"] != "required" {
		t.Errorf("positive Chat tool_choice = %v, want required", cm["tool_choice"])
	}
	if tools := cm["tools"].([]any); len(tools) != 1 || tools[0].(map[string]any)["function"].(map[string]any)["name"] != "get_weather" {
		t.Errorf("positive Chat narrowed tools wrong: %v", cm["tools"])
	}

	am := r296vcEncodeFromResponses(t, raw, codec.ProtocolAnthropic)
	atc, _ := am["tool_choice"].(map[string]any)
	if atc == nil || atc["type"] != "any" {
		t.Errorf("positive Anthropic tool_choice = %v, want type=any", am["tool_choice"])
	}
	if tools := am["tools"].([]any); len(tools) != 1 || tools[0].(map[string]any)["name"] != "get_weather" {
		t.Errorf("positive Anthropic narrowed tools wrong: %v", am["tools"])
	}
}
