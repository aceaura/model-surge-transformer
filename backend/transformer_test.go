package transformer_test

import (
	"encoding/json"
	"strings"
	"testing"

	transformer "github.com/aceaura/model-surge-transformer/backend"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

const anthropicBody = `{
  "model": "claude-test",
  "max_tokens": 256,
  "system": [{"type": "text", "text": "be terse", "cache_control": {"type": "ephemeral"}}],
  "messages": [{"role": "user", "content": [{"type": "text", "text": "hi"}]}],
  "tools": [{"name": "get_weather", "description": "weather", "input_schema": {"type": "object", "properties": {"city": {"type": "string"}}}}]
}`

func decode(t *testing.T, tr *transformer.Transformer) *ir.Request {
	t.Helper()
	res, err := tr.DecodeRequest(codec.ProtocolAnthropic, []byte(anthropicBody))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	return res.Request
}

func TestAttemptCloneIsolationAcrossTargets(t *testing.T) {
	tr, _ := transformer.New()
	orig := decode(t, tr)
	before, _ := json.Marshal(orig)

	first, err := tr.EncodeRequestFrom(codec.ProtocolAnthropic, orig, transformer.Target{
		Protocol: codec.ProtocolGemini, NativeModel: "gemini-test",
	})
	if err != nil {
		t.Fatalf("gemini encode: %v", err)
	}
	second, err := tr.EncodeRequestFrom(codec.ProtocolAnthropic, orig, transformer.Target{
		Protocol: codec.ProtocolChatCompletions, NativeModel: "gpt-test",
	})
	if err != nil {
		t.Fatalf("chat encode: %v", err)
	}
	after, _ := json.Marshal(orig)
	if string(before) != string(after) {
		t.Fatal("original IR mutated by attempts")
	}
	if orig.Model != "claude-test" {
		t.Fatalf("original model rewritten: %s", orig.Model)
	}
	// 第二目标不得残留第一目标专属字段。
	if strings.Contains(string(second.Body), "systemInstruction") || strings.Contains(string(second.Body), "generationConfig") {
		t.Fatal("chat body carries gemini-native fields")
	}
	if strings.Contains(string(first.Body), "\"tool_calls\"") {
		t.Fatal("gemini body carries chat-native tool_calls")
	}
	if !strings.Contains(string(second.Body), "gpt-test") {
		t.Fatal("chat body lacks per-attempt native model")
	}
	// gemini 的 native model 落在 URL 而非 body：按 Endpoint 断言。
	gc, _ := codec.Outbound(codec.ProtocolGemini)
	url, _ := gc.Endpoint("https://example.invalid", "gemini-test", true)
	if !strings.Contains(url, "gemini-test") {
		t.Fatalf("gemini endpoint lacks native model: %s", url)
	}
}

func TestStrictRejectsRealLoss(t *testing.T) {
	strict, _ := transformer.New(transformer.WithStrict(true))
	compat, _ := transformer.New()
	req := decode(t, strict)
	target := transformer.Target{Protocol: codec.ProtocolChatCompletions, NativeModel: "gpt-test"}

	_, err := strict.EncodeRequestFrom(codec.ProtocolAnthropic, req, target)
	if err == nil {
		t.Fatal("strict must reject cache_control loss to chat")
	}
	use, ok := err.(*transformer.UnsupportedSemanticError)
	if !ok || !codec.HasLoss(use.Diagnostics) {
		t.Fatalf("want UnsupportedSemanticError with loss, got %v", err)
	}
	res, err := compat.EncodeRequestFrom(codec.ProtocolAnthropic, req, target)
	if err != nil {
		t.Fatalf("compat encode: %v", err)
	}
	if !codec.HasLoss(res.Diagnostics) {
		t.Fatal("compat must report the loss as diagnostic")
	}
	for _, d := range res.Diagnostics {
		if d.Code == "" || d.To != codec.ProtocolChatCompletions || d.From != codec.ProtocolAnthropic {
			t.Fatalf("diagnostic lacks stable code/from/to: %+v", d)
		}
	}
}

func TestUnknownProtocol(t *testing.T) {
	tr, _ := transformer.New()
	if _, err := tr.DecodeRequest("nope", []byte("{}")); err == nil {
		t.Fatal("unknown inbound must error")
	}
	req := decode(t, tr)
	if _, err := tr.EncodeRequest(req, transformer.Target{Protocol: "nope"}); err == nil {
		t.Fatal("unknown outbound must error")
	}
	if _, err := tr.NewBridge("nope", codec.ProtocolGemini, req); err == nil {
		t.Fatal("unknown bridge inbound must error")
	}
}

func TestProtocolsSnapshotDirections(t *testing.T) {
	tr, _ := transformer.New()
	infos := tr.Protocols()
	byName := map[string]transformer.ProtocolInfo{}
	for _, i := range infos {
		byName[i.Name] = i
	}
	g, ok := byName[codec.ProtocolGemini]
	if !ok || g.Inbound || !g.Outbound {
		t.Fatalf("gemini must be outbound-only: %+v", g)
	}
	for _, n := range []string{codec.ProtocolAnthropic, codec.ProtocolChatCompletions, codec.ProtocolResponses} {
		i, ok := byName[n]
		if !ok || !i.Inbound || !i.Outbound {
			t.Fatalf("%s must be bidirectional: %+v", n, i)
		}
	}
}

func TestWireParamReservedProtected(t *testing.T) {
	tr, _ := transformer.New()
	req := decode(t, tr)
	res, err := tr.EncodeRequestFrom(codec.ProtocolAnthropic, req, transformer.Target{
		Protocol:    codec.ProtocolChatCompletions,
		NativeModel: "gpt-test",
		Overrides:   json.RawMessage(`{"model": "hijack", "stream": false, "temperature": 0.1}`),
	})
	if err != nil {
		t.Fatalf("encode with overrides: %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(res.Body, &body); err != nil {
		t.Fatalf("body json: %v", err)
	}
	if body["model"] != "gpt-test" {
		t.Fatalf("reserved model overridden: %v", body["model"])
	}
	if body["temperature"] != 0.1 {
		t.Fatalf("non-reserved override not applied: %v", body["temperature"])
	}
}