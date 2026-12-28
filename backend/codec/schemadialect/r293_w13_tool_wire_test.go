package schemadialect_test

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
)

// End-to-end proof on real EncodeRequestLossy wire output for both OpenAI tool targets.
func TestW13EncodeRequestLossyStripsPythonInvalidToolRegexes(t *testing.T) {
	badPatterns := map[string]string{
		"p_midflag":  "a(?i)b",
		"p_unclosed": "[",
		"p_paren":    "(unclosed",
		"p_lonepar":  "a)b",
		"p_backsl":   "abc\\",
		"p_jsk":      `\k<foo>`,
	}
	goodPatterns := map[string]string{
		"k_flag":    `(?i)^abc$`,
		"k_cls1":    `[]]`,
		"k_named":   `(?P<x>a)(?P=x)`,
		"k_comment": `(?# ( [ )abc`,
	}
	props := map[string]any{}
	for k, v := range badPatterns {
		props[k] = map[string]any{"type": "string", "pattern": v}
	}
	for k, v := range goodPatterns {
		props[k] = map[string]any{"type": "string", "pattern": v}
	}
	schema := map[string]any{
		"type":                 "object",
		"properties":           props,
		"patternProperties":    map[string]any{"a(?i)b": map[string]any{"type": "string"}, "^[a-z]+$": map[string]any{"type": "string"}},
		"additionalProperties": false,
	}

	for _, target := range []string{"chat_completions", "responses"} {
		for _, strict := range []bool{false, true} {
			var rawIn []byte
			if target == "chat_completions" {
				fn := map[string]any{"name": "f", "description": "test", "parameters": schema}
				if strict {
					fn["strict"] = true
				}
				rawIn, _ = json.Marshal(map[string]any{
					"model":    "gpt-4o",
					"tools":    []any{map[string]any{"type": "function", "function": fn}},
					"messages": []any{map[string]any{"role": "user", "content": "hi"}},
				})
			} else {
				tool := map[string]any{"type": "function", "name": "f", "description": "test", "parameters": schema}
				if strict {
					tool["strict"] = true
				}
				rawIn, _ = json.Marshal(map[string]any{
					"model": "gpt-4o",
					"tools": []any{tool},
					"input": "hi",
				})
			}
			ic, ok := codec.Inbound(target)
			if !ok {
				t.Fatalf("inbound %s missing", target)
			}
			oc, ok := codec.Outbound(target)
			if !ok {
				t.Fatalf("outbound %s missing", target)
			}
			req, err := ic.DecodeRequest(rawIn)
			if err != nil {
				t.Fatalf("%s DecodeRequest: %v", target, err)
			}
			b, _, err := oc.(codec.LossyEncoder).EncodeRequestLossy(req)
			if err != nil {
				t.Fatalf("%s EncodeRequestLossy: %v", target, err)
			}
			var m map[string]any
			if err := json.Unmarshal(b, &m); err != nil {
				t.Fatal(err)
			}
			tools := m["tools"].([]any)
			tool0 := tools[0].(map[string]any)
			var params map[string]any
			if target == "chat_completions" {
				params = tool0["function"].(map[string]any)["parameters"].(map[string]any)
			} else {
				params = tool0["parameters"].(map[string]any)
			}
			outProps := params["properties"].(map[string]any)
			for k, pat := range badPatterns {
				if _, ok := outProps[k].(map[string]any)["pattern"]; ok {
					t.Errorf("target=%s strict=%v leaked bad pattern %s=%q onto wire: %s", target, strict, k, pat, b)
				}
			}
			for k, pat := range goodPatterns {
				got, _ := outProps[k].(map[string]any)["pattern"].(string)
				if got != pat {
					t.Errorf("target=%s strict=%v good pattern %s lost or altered: got %q want %q", target, strict, k, got, pat)
				}
			}
			pp := params["patternProperties"].(map[string]any)
			if _, ok := pp["a(?i)b"]; ok {
				t.Errorf("target=%s strict=%v leaked bad patternProperties key a(?i)b: %s", target, strict, b)
			}
			if _, ok := pp["^[a-z]+$"]; !ok {
				t.Errorf("target=%s strict=%v lost good patternProperties key ^[a-z]+$: %s", target, strict, b)
			}
		}
	}
}
