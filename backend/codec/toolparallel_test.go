package codec_test

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func decodeVia(t *testing.T, proto, body string) *ir.Request {
	t.Helper()
	in, ok := codec.Inbound(proto)
	if !ok {
		t.Fatalf("no inbound %s", proto)
	}
	req, err := in.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("%s DecodeRequest: %v", proto, err)
	}
	return req
}

func encodeMap(t *testing.T, proto string, req *ir.Request) map[string]any {
	t.Helper()
	oc, ok := codec.Outbound(proto)
	if !ok {
		t.Fatalf("no outbound %s", proto)
	}
	out, _, err := oc.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("%s EncodeRequestLossy: %v", proto, err)
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("%s output not json: %v", proto, err)
	}
	return m
}

// TestAnthropicNoneToolChoiceOmitsDisableParallel 覆盖 R6-R1 A/B/C/D。
func TestAnthropicNoneToolChoiceOmitsDisableParallel(t *testing.T) {
	chatBase := func(tc string) *ir.Request {
		body := `{"model":"m","messages":[{"role":"user","content":"hi"}],` +
			`"tools":[{"type":"function","function":{"name":"f","parameters":{"type":"object"}}}],` +
			`"parallel_tool_calls":false` + tc + `}`
		return decodeVia(t, codec.ProtocolChatCompletions, body)
	}
	// A: tool_choice "none" + parallel_tool_calls false -> {"type":"none"} 无 disable 字段
	m := encodeMap(t, codec.ProtocolAnthropic, chatBase(`,"tool_choice":"none"`))
	tc, ok := m["tool_choice"].(map[string]any)
	if !ok || tc["type"] != "none" {
		t.Fatalf("A tool_choice = %v", m["tool_choice"])
	}
	if _, has := tc["disable_parallel_tool_use"]; has {
		t.Fatalf("A tool_choice none 携带非法 disable_parallel_tool_use: %v", tc)
	}

	// B: auto + parallel false -> auto + disable_parallel_tool_use:true
	m = encodeMap(t, codec.ProtocolAnthropic, chatBase(`,"tool_choice":"auto"`))
	tc = m["tool_choice"].(map[string]any)
	if tc["type"] != "auto" || tc["disable_parallel_tool_use"] != true {
		t.Fatalf("B tool_choice = %v", tc)
	}

	// C: 不传 tool_choice，只 parallel false -> 合成 auto + disable true
	m = encodeMap(t, codec.ProtocolAnthropic, chatBase(""))
	tc = m["tool_choice"].(map[string]any)
	if tc["type"] != "auto" || tc["disable_parallel_tool_use"] != true {
		t.Fatalf("C tool_choice = %v", tc)
	}

	// D: Anthropic 原生 none 入站同协议往返 -> 严格等于 {"type":"none"}
	req := decodeVia(t, codec.ProtocolAnthropic,
		`{"model":"m","max_tokens":64,"messages":[{"role":"user","content":"hi"}],`+
			`"tools":[{"name":"f","input_schema":{"type":"object"}}],"tool_choice":{"type":"none"}}`)
	m = encodeMap(t, codec.ProtocolAnthropic, req)
	tc = m["tool_choice"].(map[string]any)
	if len(tc) != 1 || tc["type"] != "none" {
		t.Fatalf("D tool_choice = %v, want 仅含 type:none", tc)
	}
}

// TestNoToolsDropsParallelToolCallsEverywhere 覆盖 R6-R2 场景 1/2/3。
func TestNoToolsDropsParallelToolCallsEverywhere(t *testing.T) {
	// 1: Responses 入站 tools 只有 web_search（出站函数工具为空）+ parallel false + tool_choice auto
	r1 := decodeVia(t, codec.ProtocolResponses,
		`{"model":"gpt-x","input":"hi","tools":[{"type":"web_search"}],"parallel_tool_calls":false,"tool_choice":"auto"}`)
	for _, out := range []string{codec.ProtocolChatCompletions, codec.ProtocolResponses} {
		m := encodeMap(t, out, r1)
		if _, has := m["tool_choice"]; has {
			t.Errorf("case1 %s 残留 tool_choice: %v", out, m["tool_choice"])
		}
		if _, has := m["parallel_tool_calls"]; has {
			t.Errorf("case1 %s 残留 parallel_tool_calls: %v", out, m["parallel_tool_calls"])
		}
	}

	// 2: Chat 无 tools 只带 parallel_tool_calls:false
	r2 := decodeVia(t, codec.ProtocolChatCompletions,
		`{"model":"gpt-x","messages":[{"role":"user","content":"hi"}],"parallel_tool_calls":false}`)
	for _, out := range []string{codec.ProtocolChatCompletions, codec.ProtocolResponses} {
		m := encodeMap(t, out, r2)
		if _, has := m["parallel_tool_calls"]; has {
			t.Errorf("case2 %s 残留 parallel_tool_calls: %v", out, m["parallel_tool_calls"])
		}
	}

	// 3: 正对照，有函数工具时 parallel_tool_calls:false 保留
	r3 := decodeVia(t, codec.ProtocolChatCompletions,
		`{"model":"gpt-x","messages":[{"role":"user","content":"hi"}],"parallel_tool_calls":false,`+
			`"tools":[{"type":"function","function":{"name":"f","parameters":{"type":"object"}}}]}`)
	for _, out := range []string{codec.ProtocolChatCompletions, codec.ProtocolResponses} {
		m := encodeMap(t, out, r3)
		if m["parallel_tool_calls"] != false {
			t.Errorf("case3 %s parallel_tool_calls 被过度清除: %v", out, m["parallel_tool_calls"])
		}
	}
}

// TestGeminiInboundToolConfigSnakeCaseAliases 覆盖 R6-R5 四组输入。
func TestGeminiInboundToolConfigSnakeCaseAliases(t *testing.T) {
	toolsDecl := `"tools":[{"functionDeclarations":[{"name":"get_weather","parameters":{"type":"OBJECT","properties":{}}},` +
		`{"name":"get_time","parameters":{"type":"OBJECT","properties":{}}}]}]`
	contents := `"model":"gemini-x","contents":[{"role":"user","parts":[{"text":"weather?"}]}],`

	// 1: 全蛇形 ANY + 单 allowed_function_names -> 具名 tool 强制
	r1 := decodeVia(t, codec.ProtocolGemini, `{`+contents+toolsDecl+`,
		"tool_config":{"function_calling_config":{"mode":"ANY","allowed_function_names":["get_weather"]}}}`)
	if r1.ToolChoice == nil || r1.ToolChoice.Mode != ir.ToolChoiceTool || r1.ToolChoice.Name != "get_weather" {
		t.Fatalf("case1 ToolChoice = %+v", r1.ToolChoice)
	}
	ma := encodeMap(t, codec.ProtocolAnthropic, r1)["tool_choice"].(map[string]any)
	if ma["type"] != "tool" || ma["name"] != "get_weather" {
		t.Fatalf("case1 anthropic tool_choice = %v", ma)
	}
	mc := encodeMap(t, codec.ProtocolChatCompletions, r1)["tool_choice"].(map[string]any)
	if mc["type"] != "function" {
		t.Fatalf("case1 chat tool_choice = %v", mc)
	}

	// 2: 蛇形 NONE（即使带 allowed_function_names 也是禁调）-> none
	r2 := decodeVia(t, codec.ProtocolGemini, `{`+contents+toolsDecl+`,
		"tool_config":{"function_calling_config":{"mode":"NONE","allowed_function_names":["get_weather"]}}}`)
	if r2.ToolChoice == nil || r2.ToolChoice.Mode != ir.ToolChoiceNone {
		t.Fatalf("case2 ToolChoice = %+v, want none", r2.ToolChoice)
	}
	ma2 := encodeMap(t, codec.ProtocolAnthropic, r2)["tool_choice"].(map[string]any)
	if ma2["type"] != "none" {
		t.Fatalf("case2 anthropic tool_choice = %v", ma2)
	}
	if mc2 := encodeMap(t, codec.ProtocolChatCompletions, r2)["tool_choice"]; mc2 != "none" {
		t.Fatalf("case2 chat tool_choice = %v", mc2)
	}

	// 3: 外层冲突 camelCase 优先
	r3 := decodeVia(t, codec.ProtocolGemini, `{`+contents+toolsDecl+`,
		"toolConfig":{"functionCallingConfig":{"mode":"NONE"}},
		"tool_config":{"functionCallingConfig":{"mode":"ANY"}}}`)
	if r3.ToolChoice == nil || r3.ToolChoice.Mode != ir.ToolChoiceNone {
		t.Fatalf("case3 camelCase 未优先: %+v", r3.ToolChoice)
	}

	// 3b: 内层 allowedFunctionNames 与 allowed_function_names 冲突时 camel 优先且 [] 不被覆盖
	r3b := decodeVia(t, codec.ProtocolGemini, `{`+contents+toolsDecl+`,
		"toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":["get_weather"],"allowed_function_names":["other"]}}}`)
	if r3b.ToolChoice == nil || r3b.ToolChoice.Name != "get_weather" {
		t.Fatalf("case3b 内层 camelCase 未优先: %+v", r3b.ToolChoice)
	}

	// 4: 外层驼峰 + 内层蛇形混合
	r4 := decodeVia(t, codec.ProtocolGemini, `{`+contents+toolsDecl+`,
		"toolConfig":{"function_calling_config":{"mode":"ANY","allowed_function_names":["a","b"]}}}`)
	_ = r4
	r4 = decodeVia(t, codec.ProtocolGemini, `{`+contents+toolsDecl+`,
		"toolConfig":{"function_calling_config":{"mode":"ANY","allowed_function_names":["get_weather","get_time"]}}}`)
	if r4.ToolChoice == nil || r4.ToolChoice.Mode != ir.ToolChoiceAny || len(r4.ToolChoice.AllowedTools) != 2 {
		t.Fatalf("case4 ToolChoice = %+v, want any + 2 allowed", r4.ToolChoice)
	}
	ma4 := encodeMap(t, codec.ProtocolAnthropic, r4)["tool_choice"].(map[string]any)
	if ma4["type"] != "any" {
		t.Fatalf("case4 anthropic tool_choice = %v", ma4)
	}
}
