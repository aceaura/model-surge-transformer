package codec_test

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func encodeAnthOrderCase(t *testing.T, raw string) map[string]any {
	t.Helper()
	ic, ok := codec.Inbound("anthropic")
	if !ok {
		t.Fatal("no anthropic inbound")
	}
	req, err := ic.DecodeRequest([]byte(raw))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	oc, _ := codec.Outbound("anthropic")
	body, _, err := oc.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestAnthropicShapeHoistsThinkingBeforeToolUse(t *testing.T) {
	raw := `{"model":"claude-sonnet-4-5","max_tokens":4096,"thinking":{"type":"enabled","budget_tokens":1024},"tools":[{"name":"f","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":"hi"},{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"f","input":{}},{"type":"thinking","thinking":"late thought","signature":"sig123"}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}]}`
	m := encodeAnthOrderCase(t, raw)
	thk, ok := m["thinking"].(map[string]any)
	if !ok || thk["type"] != "enabled" {
		t.Errorf("thinking config should stay enabled, got %v", m["thinking"])
	}
	msgs := m["messages"].([]any)
	ac := msgs[1].(map[string]any)["content"].([]any)
	if len(ac) != 2 {
		t.Fatalf("assistant content len = %d, want 2: %v", len(ac), ac)
	}
	b0 := ac[0].(map[string]any)
	b1 := ac[1].(map[string]any)
	if b0["type"] != "thinking" || b1["type"] != "tool_use" {
		t.Errorf("expected [thinking, tool_use], got [%v, %v] (full: %v)", b0["type"], b1["type"], ac)
	}
	if b0["thinking"] != "late thought" || b0["signature"] != "sig123" {
		t.Errorf("thinking text/signature altered: %v", b0)
	}
}

func TestAnthropicShapeKeepsMultipleThinkingOrder(t *testing.T) {
	raw := `{"model":"claude-sonnet-4-5","max_tokens":4096,"thinking":{"type":"enabled","budget_tokens":1024},"messages":[{"role":"user","content":"hi"},{"role":"assistant","content":[{"type":"text","text":"intro"},{"type":"thinking","thinking":"first","signature":"sig1"},{"type":"tool_use","id":"t1","name":"f","input":{}},{"type":"thinking","thinking":"second","signature":"sig2"}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}]}`
	m := encodeAnthOrderCase(t, raw)
	msgs := m["messages"].([]any)
	ac := msgs[1].(map[string]any)["content"].([]any)
	var types, texts []string
	for _, x := range ac {
		b := x.(map[string]any)
		types = append(types, b["type"].(string))
		if b["type"] == "thinking" {
			texts = append(texts, b["thinking"].(string))
		}
	}
	wantTypes := "thinking,thinking,text,tool_use"
	got := ""
	for i, s := range types {
		if i > 0 {
			got += ","
		}
		got += s
	}
	if got != wantTypes {
		t.Errorf("types = %v, want %v", got, wantTypes)
	}
	if len(texts) != 2 || texts[0] != "first" || texts[1] != "second" {
		t.Errorf("thinking relative order changed: %v", texts)
	}
	_ = ir.BlockText
}
