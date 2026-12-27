package transformer_test

import (
	"encoding/json"
	"testing"

	transformer "github.com/aceaura/model-surge-transformer/backend"
	"github.com/aceaura/model-surge-transformer/backend/codec"
)

// 端到端验证：客户端发来空 id 的工具调用与空 id 结果时，经门面 Sanitize 后
// 不得向任何目标协议发出「无对应结果的调用」；Chat 目标也不得出现缺 id 的
// tool_calls 或缺 tool_call_id 的 tool 消息。
func TestFacadeEmptyToolCallIDsLeaveNoUnansweredCalls(t *testing.T) {
	tf, _ := transformer.New()
	cases := []struct {
		src  string
		body string
	}{
		{codec.ProtocolChatCompletions, `{"model":"gpt-4.1","messages":[` +
			`{"role":"user","content":"go"},` +
			`{"role":"assistant","tool_calls":[` +
			`{"id":"","type":"function","function":{"name":"f1","arguments":"{}"}},` +
			`{"id":"","type":"function","function":{"name":"f2","arguments":"{}"}}]},` +
			`{"role":"tool","tool_call_id":"","content":"r1"},` +
			`{"role":"tool","tool_call_id":"","content":"r2"}]}`},
		{codec.ProtocolResponses, `{"model":"gpt-4.1","input":[` +
			`{"role":"user","content":"go"},` +
			`{"type":"function_call","call_id":"","name":"f1","arguments":"{}"},` +
			`{"type":"function_call","call_id":"","name":"f2","arguments":"{}"},` +
			`{"type":"function_call_output","call_id":"","output":"r1"},` +
			`{"type":"function_call_output","call_id":"","output":"r2"}]}`},
	}
	targets := []string{
		codec.ProtocolAnthropic,
		codec.ProtocolChatCompletions,
		codec.ProtocolResponses,
		codec.ProtocolGemini,
	}
	for _, tc := range cases {
		dec, err := tf.DecodeRequest(tc.src, []byte(tc.body))
		if err != nil {
			t.Fatalf("decode %s: %v", tc.src, err)
		}
		for _, dst := range targets {
			res, err := tf.EncodeRequestFrom(tc.src, dec.Request, transformer.Target{Protocol: dst, NativeModel: "m"})
			if err != nil {
				t.Fatalf("%s -> %s encode: %v", tc.src, dst, err)
			}
			var w struct {
				Messages []map[string]any `json:"messages"`
				Input    []map[string]any `json:"input"`
			}
			if err := json.Unmarshal(res.Body, &w); err != nil {
				t.Fatalf("%s -> %s unmarshal: %v", tc.src, dst, err)
			}
			switch dst {
			case codec.ProtocolChatCompletions:
				for _, m := range w.Messages {
					if _, ok := m["tool_calls"]; ok {
						t.Fatalf("unexpected unanswered tool_calls after sanitize: %s", res.Body)
					}
				}
			case codec.ProtocolAnthropic:
				for _, m := range w.Messages {
					if cs, ok := m["content"].([]any); ok {
						for _, c := range cs {
							if cm, ok := c.(map[string]any); ok && cm["type"] == "tool_use" {
								t.Fatalf("unexpected tool_use without result: %s", res.Body)
							}
						}
					}
				}
			case codec.ProtocolResponses:
				for _, it := range w.Input {
					if it["type"] == "function_call" || it["type"] == "custom_tool_call" {
						t.Fatalf("unexpected function_call without output: %s", res.Body)
					}
				}
			}
		}
	}
}
