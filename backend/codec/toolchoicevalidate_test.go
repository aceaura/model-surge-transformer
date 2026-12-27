package codec_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func expect400(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("期望 400 入站拒绝，实际成功")
	}
	irErr, ok := err.(*ir.Error)
	if !ok || irErr.StatusCode != 400 {
		t.Fatalf("期望 *ir.Error(400)，实得 %T: %v", err, err)
	}
}

// TestToolChoiceInboundValidation 覆盖 R6-R8①②：Chat 非 function typed 对象、
// Anthropic 空 name tool 选择器一律入站 400；合法形态与旧扁平形态不误伤。
func TestToolChoiceInboundValidation(t *testing.T) {
	chatIn, _ := codec.Inbound(codec.ProtocolChatCompletions)
	anthIn, _ := codec.Inbound(codec.ProtocolAnthropic)

	for _, tc := range []string{
		`{"type":"bogus","function":{"name":"f"}}`,
		`{"type":"mcp","function":{"name":"f"}}`,
		`{"type":"function","name":"f"}`, // 扁平缺 function 包装仍拒
	} {
		_, err := chatIn.DecodeRequest([]byte(
			`{"model":"m","messages":[{"role":"user","content":"hi"}],` +
				`"tools":[{"type":"function","function":{"name":"f","parameters":{"type":"object"}}}],` +
				`"tool_choice":` + tc + `}`))
		expect400(t, err)
	}

	for _, okTC := range []string{
		`{"type":"function","function":{"name":"f"}}`,
		`{"name":"f"}`,
	} {
		r, err := chatIn.DecodeRequest([]byte(
			`{"model":"m","messages":[{"role":"user","content":"hi"}],` +
				`"tools":[{"type":"function","function":{"name":"f","parameters":{"type":"object"}}}],` +
				`"tool_choice":` + okTC + `}`))
		if err != nil || r.ToolChoice == nil || r.ToolChoice.Name != "f" || r.ToolChoice.Mode != ir.ToolChoiceTool {
			t.Fatalf("Chat 合法 tool_choice %s 被拒: r=%+v err=%v", okTC, r, err)
		}
	}

	for _, badTC := range []string{
		`{"type":"tool","name":""}`,
		`{"type":"tool"}`,
	} {
		_, err := anthIn.DecodeRequest([]byte(
			`{"model":"claude-x","max_tokens":16,"messages":[{"role":"user","content":"hi"}],` +
				`"tools":[{"name":"f","input_schema":{"type":"object"}}],` +
				`"tool_choice":` + badTC + `}`))
		expect400(t, err)
	}

	r, err := anthIn.DecodeRequest([]byte(
		`{"model":"claude-x","max_tokens":16,"messages":[{"role":"user","content":"hi"}],` +
			`"tools":[{"name":"f","input_schema":{"type":"object"}}],` +
			`"tool_choice":{"type":"tool","name":"f"}}`))
	if err != nil || r.ToolChoice == nil || r.ToolChoice.Name != "f" {
		t.Fatalf("Anthropic 合法 tool_choice 被拒: %+v %v", r, err)
	}
}

// TestAllowlistNonFunctionSelectorNotes 覆盖 R6-R8④：MCP server_label 等
// 非函数选择子绝不混进函数白名单，丢弃必须在 DecodeNotes 留痕（全丢也不例外）。
func TestAllowlistNonFunctionSelectorNotes(t *testing.T) {
	for _, proto := range []string{codec.ProtocolResponses, codec.ProtocolChatCompletions} {
		in, _ := codec.Inbound(proto)
		var body string
		if proto == codec.ProtocolResponses {
			body = `{"model":"m","input":"hi","tools":[{"type":"function","name":"f","parameters":{"type":"object"}}],` +
				`"tool_choice":{"type":"allowed_tools","mode":"auto","tools":[{"type":"mcp","server_label":"s"},{"type":"function","name":"f"}]}}`
		} else {
			body = `{"model":"m","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function","function":{"name":"f"}}],` +
				`"tool_choice":{"type":"allowed_tools","allowed_tools":{"mode":"auto","tools":[{"type":"mcp","server_label":"s"},{"type":"function","function":{"name":"f"}}]}}}`
		}
		r, err := in.DecodeRequest([]byte(body))
		if err != nil {
			t.Fatalf("%s decode: %v", proto, err)
		}
		if len(r.ToolChoice.AllowedTools) != 1 || r.ToolChoice.AllowedTools[0] != "f" {
			t.Fatalf("%s AllowedTools=%v, want [f]（server_label 不得混入）", proto, r.ToolChoice.AllowedTools)
		}
		if !strings.Contains(strings.Join(r.DecodeNotes, "; "), "non-function selector") {
			t.Errorf("%s 未记录非函数选择子丢弃注记: %v", proto, r.DecodeNotes)
		}

		// 全为非函数选择子：AllowedTools 为空（AllowlistApplies=false），但绝不能零注记静默
		if proto == codec.ProtocolResponses {
			body = `{"model":"m","input":"hi","tools":[{"type":"function","name":"f","parameters":{"type":"object"}}],` +
				`"tool_choice":{"type":"allowed_tools","mode":"required","tools":[{"type":"mcp","server_label":"s"}]}}`
		} else {
			body = `{"model":"m","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function","function":{"name":"f"}}],` +
				`"tool_choice":{"type":"allowed_tools","allowed_tools":{"mode":"required","tools":[{"type":"mcp","server_label":"s"}]}}}`
		}
		r2, err := in.DecodeRequest([]byte(body))
		if err != nil {
			t.Fatalf("%s decode all-mcp: %v", proto, err)
		}
		if len(r2.ToolChoice.AllowedTools) != 0 {
			t.Errorf("%s MCP-only 白名单不应产函数名: %v", proto, r2.ToolChoice.AllowedTools)
		}
		if len(r2.DecodeNotes) == 0 {
			t.Errorf("%s MCP-only 白名单完全静默退化", proto)
		}
	}
}
