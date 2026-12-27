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

const r251wbNSRequest = `{
	"model":"gpt-5",
	"input":[
		{"role":"user","content":"weather in Paris?"},
		{"type":"function_call","id":"fc_1","call_id":"callWxNs1pQ7","name":"get","namespace":"weather","arguments":"{\"city\":\"Paris\"}"},
		{"type":"function_call_output","call_id":"callWxNs1pQ7","output":"sunny"},
		{"type":"function_call","id":"fc_2","call_id":"callWxNs2pQ8","name":"read","namespace":"mcp__fs__","arguments":"{\"path\":\"a\"}"},
		{"type":"function_call_output","call_id":"callWxNs2pQ8","output":"file"}
	],
	"tools":[
		{"type":"namespace","name":"weather","tools":[{"type":"function","name":"get","parameters":{"type":"object"}}]},
		{"type":"namespace","name":"mcp__fs__","tools":[{"type":"function","name":"read","parameters":{"type":"object"}}]}
	]
}`

func r251wbDecodeNS(t *testing.T) *ir.Request {
	t.Helper()
	ic, ok := codec.Inbound("responses")
	if !ok {
		t.Fatal("responses inbound missing")
	}
	req, err := ic.DecodeRequest([]byte(r251wbNSRequest))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	return req
}

func r251wbEncodeReq(t *testing.T, proto string, req *ir.Request) map[string]any {
	t.Helper()
	oc, ok := codec.Outbound(proto)
	if !ok {
		t.Fatal("missing outbound " + proto)
	}
	body, err := oc.EncodeRequest(req.Clone())
	if err != nil {
		t.Fatalf("EncodeRequest %s: %v", proto, err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func r251wbWalkAny(v any, fn func(map[string]any)) {
	switch x := v.(type) {
	case map[string]any:
		fn(x)
		for _, val := range x {
			r251wbWalkAny(val, fn)
		}
	case []any:
		for _, val := range x {
			r251wbWalkAny(val, fn)
		}
	}
}

func TestR251WBResponsesNamespaceHistoryMatchesAnthropic(t *testing.T) {
	m := r251wbEncodeReq(t, "anthropic", r251wbDecodeNS(t))
	declared := map[string]bool{}
	for _, tb := range m["tools"].([]any) {
		tm := tb.(map[string]any)
		if name, ok := tm["name"].(string); ok {
			declared[name] = true
		}
	}
	if !declared["weather__get"] || !declared["mcp__fs__read"] {
		t.Fatalf("expected flattened namespace declarations weather__get and mcp__fs__read, got %v", declared)
	}
	calls := 0
	r251wbWalkAny(m["messages"], func(obj map[string]any) {
		if obj["type"] == "tool_use" {
			calls++
			name, _ := obj["name"].(string)
			if !declared[name] {
				t.Errorf("Anthropic history tool_use name %q is NOT among declared tools %v", name, declared)
			}
		}
	})
	if calls != 2 {
		t.Fatalf("expected 2 tool_use blocks in history, got %d", calls)
	}
}

func TestR251WBResponsesNamespaceHistoryMatchesChatAndGemini(t *testing.T) {
	req := r251wbDecodeNS(t)
	cm := r251wbEncodeReq(t, "chat_completions", req)
	chatDecl := map[string]bool{}
	for _, tb := range cm["tools"].([]any) {
		fn := tb.(map[string]any)["function"].(map[string]any)
		chatDecl[fn["name"].(string)] = true
	}
	chatCalls := 0
	for _, msg := range cm["messages"].([]any) {
		mm := msg.(map[string]any)
		if tcs, ok := mm["tool_calls"].([]any); ok {
			for _, tc := range tcs {
				chatCalls++
				fn := tc.(map[string]any)["function"].(map[string]any)
				name := fn["name"].(string)
				if !chatDecl[name] {
					t.Errorf("Chat tool_calls function.name %q not in declared functions %v", name, chatDecl)
				}
			}
		}
	}
	if chatCalls != 2 {
		t.Fatalf("expected 2 chat tool calls, got %d", chatCalls)
	}

	gm := r251wbEncodeReq(t, "gemini", req)
	gemDecl := map[string]bool{}
	for _, tg := range gm["tools"].([]any) {
		for _, fd := range tg.(map[string]any)["functionDeclarations"].([]any) {
			gemDecl[fd.(map[string]any)["name"].(string)] = true
		}
	}
	fcCount, frCount := 0, 0
	r251wbWalkAny(gm["contents"], func(obj map[string]any) {
		if fc, ok := obj["functionCall"].(map[string]any); ok {
			fcCount++
			name := fc["name"].(string)
			if !gemDecl[name] {
				t.Errorf("Gemini functionCall.name %q not in functionDeclarations %v", name, gemDecl)
			}
		}
		if fr, ok := obj["functionResponse"].(map[string]any); ok {
			frCount++
			name := fr["name"].(string)
			if !gemDecl[name] {
				t.Errorf("Gemini functionResponse.name %q not in functionDeclarations %v", name, gemDecl)
			}
		}
	})
	if fcCount != 2 || frCount != 2 {
		t.Fatalf("expected 2 functionCall and 2 functionResponse, got %d / %d", fcCount, frCount)
	}
}

func TestR251WBPositiveResponsesNamespaceSameFamilyWirePreserved(t *testing.T) {
	rm := r251wbEncodeReq(t, "responses", r251wbDecodeNS(t))
	s := ""
	b, _ := json.Marshal(rm["input"])
	s = string(b)
	if !strings.Contains(s, `"name":"get"`) || !strings.Contains(s, `"namespace":"weather"`) {
		t.Errorf("same-family Responses function_call must keep child name and namespace: %s", s)
	}
	if !strings.Contains(s, `"name":"read"`) || !strings.Contains(s, `"namespace":"mcp__fs__"`) {
		t.Errorf("same-family Responses function_call mcp__fs__ namespace lost: %s", s)
	}
}

func TestR251WBPositiveTopLevelFunctionHistoryUnchanged(t *testing.T) {
	ic, _ := codec.Inbound("responses")
	raw := `{"model":"gpt-5","input":[{"type":"function_call","call_id":"callWxPlain9kL2","name":"get_weather","arguments":"{}"},{"type":"function_call_output","call_id":"callWxPlain9kL2","output":"ok"}],"tools":[{"type":"function","name":"get_weather","parameters":{"type":"object"}}]}`
	req, err := ic.DecodeRequest([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	for _, proto := range []string{"anthropic", "chat_completions", "gemini"} {
		m := r251wbEncodeReq(t, proto, req)
		s, _ := json.Marshal(m)
		if !strings.Contains(string(s), "get_weather") || strings.Contains(string(s), "__get_weather") {
			t.Errorf("%s plain function name mangled: %s", proto, s)
		}
	}
}

func TestR251WBPositiveNamespaceSelfNamedChildNotDoublePrefixed(t *testing.T) {
	ic, _ := codec.Inbound("responses")
	raw := `{"model":"gpt-5","input":[{"type":"function_call","call_id":"callWxPlain9kL2","name":"ns","namespace":"ns","arguments":"{}"}],"tools":[{"type":"namespace","name":"ns","tools":[{"type":"function","name":"ns","parameters":{"type":"object"}}]}]}`
	req, err := ic.DecodeRequest([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	am := r251wbEncodeReq(t, "anthropic", req)
	s, _ := json.Marshal(am)
	// qualifyNamespaceToolName("ns","ns") == "ns": both declaration and call are "ns".
	if strings.Count(string(s), `"name":"ns"`) != 2 {
		t.Errorf("self-named namespace child should emit two name:ns entries (decl + call): %s", s)
	}
}
