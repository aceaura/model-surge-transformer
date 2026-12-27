package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r169Encode(t *testing.T, model string, req *ir.Request) (map[string]any, []string) {
	t.Helper()
	oc, ok := codec.Outbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("anthropic outbound missing")
	}
	cp := *req
	cp.Model = model
	le := oc.(codec.LossyEncoder)
	body, notes, err := le.EncodeRequestLossy(&cp)
	if err != nil {
		t.Fatalf("EncodeRequestLossy: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	return m, notes
}

func r169ServerTool(name, serverType, raw string) ir.Tool {
	return ir.Tool{Name: name, ServerType: serverType, ServerRaw: json.RawMessage(raw)}
}

func TestAnthropicDropsRejectedComputerToolVersions(t *testing.T) {
	cases := []struct {
		serverType string
		model      string
	}{
		{"computer_20251124", "claude-opus-5-5"},
		{"computer_20250124", "claude-opus-4-7"},
		{"computer_20250124", "claude-haiku-5-5"},
	}
	for _, tc := range cases {
		raw := `{"type":"` + tc.serverType + `","name":"computer","display_width_px":1024,"display_height_px":768}`
		req := &ir.Request{
			MaxTokens: 1024,
			Messages:  []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
			Tools: []ir.Tool{
				r169ServerTool("computer", tc.serverType, raw),
				{Name: "get_weather", Schema: `{"type":"object","properties":{"city":{"type":"string"}}}`},
				r169ServerTool("web_search", "web_search_20250305", `{"type":"web_search_20250305","name":"web_search"}`),
			},
		}
		m, notes := r169Encode(t, tc.model, req)
		tools, _ := m["tools"].([]any)
		typesSeen := map[string]bool{}
		for _, tv := range tools {
			tm, _ := tv.(map[string]any)
			tp, _ := tm["type"].(string)
			if tp != "" {
				typesSeen[tp] = true
			} else if name, _ := tm["name"].(string); name != "" {
				typesSeen["custom:"+name] = true
			}
		}
		if typesSeen[tc.serverType] {
			t.Errorf("%s/%s: rejected computer tool still present in tools=%v", tc.model, tc.serverType, tools)
		}
		if !typesSeen["custom:get_weather"] || !typesSeen["web_search_20250305"] {
			t.Errorf("%s/%s: unrelated custom/web_search tools must survive, got %v", tc.model, tc.serverType, tools)
		}
		if !strings.Contains(strings.Join(notes, "\n"), "dropped tools[computer]") {
			t.Errorf("%s/%s: expected dropped tools[computer] note, got %v", tc.model, tc.serverType, notes)
		}
	}
}

func TestAnthropicDropsRejectedComputerToolFixesForcedToolChoice(t *testing.T) {
	raw := `{"type":"computer_20251124","name":"computer","display_width_px":1024,"display_height_px":768}`
	req := &ir.Request{
		MaxTokens:  1024,
		Messages:   []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
		Tools:      []ir.Tool{r169ServerTool("computer", "computer_20251124", raw)},
		ToolChoice: &ir.ToolChoice{Mode: ir.ToolChoiceTool, Name: "computer"},
	}
	m, notes := r169Encode(t, "claude-opus-5-5", req)
	if _, ok := m["tools"]; ok {
		if tools, _ := m["tools"].([]any); len(tools) > 0 {
			t.Errorf("expected rejected computer tool removed, got tools=%v", tools)
		}
	}
	if tc, ok := m["tool_choice"].(map[string]any); ok && tc["type"] == "tool" {
		t.Errorf("tool_choice must not reference removed computer tool: %v", tc)
	}
	joined := strings.Join(notes, "\n")
	if !strings.Contains(joined, "dropped tools[computer]") {
		t.Errorf("expected dropped tools[computer] note, got %v", notes)
	}
}

func TestAnthropicKeepsSupportedComputerToolVersionsAndUnknownModels(t *testing.T) {
	cases := []struct {
		serverType string
		model      string
	}{
		{"computer_20251124", "claude-sonnet-4-6"},
		{"computer_20251124", "claude"},
		{"computer_20250124", "claude-haiku-4-5-20251001"},
		{"computer_20251124", "anthropic.claude-opus-5-5-20261101-v1:0"}, // Bedrock fail-open
	}
	for _, tc := range cases {
		raw := `{"type":"` + tc.serverType + `","name":"computer","display_width_px":1024,"display_height_px":768}`
		req := &ir.Request{
			MaxTokens: 1024,
			Messages:  []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
			Tools:     []ir.Tool{r169ServerTool("computer", tc.serverType, raw)},
		}
		m, notes := r169Encode(t, tc.model, req)
		tools, _ := m["tools"].([]any)
		if len(tools) != 1 {
			t.Errorf("%s/%s: expected computer tool preserved, got tools=%v", tc.model, tc.serverType, tools)
			continue
		}
		if strings.Contains(strings.Join(notes, "\n"), "dropped tools[computer]") {
			t.Errorf("%s/%s: unexpected drop note: %v", tc.model, tc.serverType, notes)
		}
	}
}
