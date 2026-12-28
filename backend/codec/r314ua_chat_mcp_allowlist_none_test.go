// Placement: backend/codec/r314ua_chat_mcp_allowlist_none_test.go
// Package:   codec_test
//
// R314UA (W20 Lane A): Chat Completions 入站 allowed_tools 白名单全是 MCP 等
// 非函数选择子时，旧解码留成 auto/required 且 AllowedTools 为空，
// AllowlistApplies()=false 跳过收窄，出站把全量函数工具连同 auto/required 发给
// 上游——把「只允许这些非函数工具」反转成「可以/必须调被排除的函数工具」。
// 修复与姊妹 responses 解码器（91a54a4）同款：落 tool_choice none 禁调并留注记。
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

const r314uaTools = `"tools":[{"type":"function","function":{"name":"send_email","description":"send","parameters":{"type":"object"}}},` +
	`{"type":"function","function":{"name":"get_weather","description":"weather","parameters":{"type":"object"}}}]`

func r314uaChatBody(mode, selectors string) string {
	return `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}],` + r314uaTools +
		`,"tool_choice":{"type":"allowed_tools","allowed_tools":{"mode":"` + mode + `","tools":[` + selectors + `]}}}`
}

func r314uaDecodeChat(t *testing.T, raw string) *ir.Request {
	t.Helper()
	ic, ok := codec.Inbound(codec.ProtocolChatCompletions)
	if !ok {
		t.Fatal("chatcompletions inbound missing")
	}
	req, err := ic.DecodeRequest([]byte(raw))
	if err != nil {
		t.Fatalf("chat DecodeRequest: %v", err)
	}
	return req
}

func r314uaEncodeFromChat(t *testing.T, raw, outProto string) map[string]any {
	t.Helper()
	req := r314uaDecodeChat(t, raw)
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

func r314uaAssertForbidsToolCalls(t *testing.T, label string, m map[string]any, outProto string) {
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

// TestR314UAChatMCPOnlyAllowlistModeNone 锁定 IR 层：全非函数选择子的白名单
// 必须落 Mode=none（而非 auto/required 配空白名单），并留回退注记。
func TestR314UAChatMCPOnlyAllowlistModeNone(t *testing.T) {
	for _, mode := range []string{"auto", "required"} {
		req := r314uaDecodeChat(t, r314uaChatBody(mode, `{"type":"mcp","server_label":"deepwiki"}`))
		if req.ToolChoice == nil {
			t.Fatalf("mode=%s: tool_choice dropped entirely", mode)
		}
		if req.ToolChoice.Mode != ir.ToolChoiceNone {
			t.Errorf("mode=%s: IR ToolChoice.Mode = %v, want none (empty function allowlist must not reverse into auto/required over all declared tools)", mode, req.ToolChoice.Mode)
		}
		if len(req.ToolChoice.AllowedTools) != 0 {
			t.Errorf("mode=%s: MCP server_label leaked into function allowlist: %v", mode, req.ToolChoice.AllowedTools)
		}
		joined := strings.Join(req.DecodeNotes, "; ")
		if !strings.Contains(joined, "fell back to tool_choice none") {
			t.Errorf("mode=%s: missing none-fallback note: %v", mode, req.DecodeNotes)
		}
	}
	// MCP 选择子自带 name 也不得混进函数白名单（与 responses 侧 r296 同口径）。
	req := r314uaDecodeChat(t, r314uaChatBody("required", `{"type":"mcp","server_label":"s","name":"send_email"}`))
	if req.ToolChoice == nil || req.ToolChoice.Mode != ir.ToolChoiceNone || len(req.ToolChoice.AllowedTools) != 0 {
		t.Errorf("mcp-with-name: IR = %+v, want mode=none and empty function allowlist (server tool name must not narrow function tools)", req.ToolChoice)
	}
}

// TestR314UAChatMCPOnlyAllowlistForbidsToolCalls 锁定四族出站线格式：
// 被排除的函数工具绝不能以 auto/required/any 形态发给上游。
func TestR314UAChatMCPOnlyAllowlistForbidsToolCalls(t *testing.T) {
	for _, mode := range []string{"auto", "required"} {
		raw := r314uaChatBody(mode, `{"type":"mcp","server_label":"deepwiki"}`)
		for _, outProto := range []string{codec.ProtocolAnthropic, codec.ProtocolChatCompletions, codec.ProtocolResponses, codec.ProtocolGemini} {
			m := r314uaEncodeFromChat(t, raw, outProto)
			r314uaAssertForbidsToolCalls(t, "chat mcp-only mode="+mode, m, outProto)
		}
	}
	// MCP 选择子自带 name 也不得混进函数白名单后被强制调用。
	raw := r314uaChatBody("required", `{"type":"mcp","server_label":"s","name":"send_email"}`)
	for _, outProto := range []string{codec.ProtocolAnthropic, codec.ProtocolChatCompletions, codec.ProtocolResponses, codec.ProtocolGemini} {
		m := r314uaEncodeFromChat(t, raw, outProto)
		r314uaAssertForbidsToolCalls(t, "chat mcp-with-name", m, outProto)
	}
}

// TestR314UAChatFunctionAllowlistStillNarrows 是正向对照：含函数选择子的白名单
// 仍按名字收窄声明工具并保持 auto/required 语义（修复不得误伤）。
func TestR314UAChatFunctionAllowlistStillNarrows(t *testing.T) {
	raw := r314uaChatBody("required", `{"type":"mcp","server_label":"s"},{"type":"function","function":{"name":"get_weather"}}`)
	req := r314uaDecodeChat(t, raw)
	if req.ToolChoice == nil || req.ToolChoice.Mode != ir.ToolChoiceAny ||
		len(req.ToolChoice.AllowedTools) != 1 || req.ToolChoice.AllowedTools[0] != "get_weather" {
		t.Fatalf("mixed allowlist IR broken: %+v", req.ToolChoice)
	}
	cm := r314uaEncodeFromChat(t, raw, codec.ProtocolChatCompletions)
	if cm["tool_choice"] != "required" {
		t.Errorf("chat tool_choice = %v, want required", cm["tool_choice"])
	}
	tools, _ := cm["tools"].([]any)
	if len(tools) != 1 {
		t.Fatalf("chat tools not narrowed to allowlist: %v", cm["tools"])
	}
	b, _ := json.Marshal(tools[0])
	if !strings.Contains(string(b), "get_weather") || strings.Contains(string(b), "send_email") {
		t.Errorf("chat narrowed tool wrong: %s", b)
	}
	am := r314uaEncodeFromChat(t, raw, codec.ProtocolAnthropic)
	tc, _ := am["tool_choice"].(map[string]any)
	if tc == nil || tc["type"] != "any" {
		t.Errorf("anthropic tool_choice = %v, want type=any", am["tool_choice"])
	}
	atools, _ := am["tools"].([]any)
	if len(atools) != 1 {
		t.Errorf("anthropic tools not narrowed: %v", am["tools"])
	}
}

// TestR314UAChatPlainToolChoiceUnaffected 是正向对照：普通字符串与具名 function
// tool_choice 不受本修复影响。
func TestR314UAChatPlainToolChoiceUnaffected(t *testing.T) {
	base := `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}],` + r314uaTools + `,"tool_choice":`
	cases := []struct {
		raw  string
		mode ir.ToolChoiceMode
		name string
	}{
		{base + `"auto"}`, ir.ToolChoiceAuto, ""},
		{base + `"required"}`, ir.ToolChoiceAny, ""},
		{base + `"none"}`, ir.ToolChoiceNone, ""},
		{base + `{"type":"function","function":{"name":"send_email"}}}`, ir.ToolChoiceTool, "send_email"},
	}
	for _, c := range cases {
		req := r314uaDecodeChat(t, c.raw)
		if req.ToolChoice == nil || req.ToolChoice.Mode != c.mode || req.ToolChoice.Name != c.name {
			t.Errorf("plain tool_choice broken: raw=%s tc=%+v want mode=%v name=%q", c.raw, req.ToolChoice, c.mode, c.name)
		}
	}
}
