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

func r260wbDecode(t *testing.T, proto, body string) *ir.Request {
	t.Helper()
	ic, ok := codec.Inbound(proto)
	if !ok {
		t.Fatalf("inbound %q missing", proto)
	}
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("%s DecodeRequest: %v", proto, err)
	}
	return req
}

func r260wbEncodeBody(t *testing.T, proto string, req *ir.Request) []byte {
	t.Helper()
	oc, ok := codec.Outbound(proto)
	if !ok {
		t.Fatalf("outbound %q missing", proto)
	}
	body, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("%s EncodeRequest: %v", proto, err)
	}
	return body
}

func r260wbEncodeMap(t *testing.T, proto string, req *ir.Request) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(r260wbEncodeBody(t, proto, req), &m); err != nil {
		t.Fatalf("unmarshal %s encoded body: %v", proto, err)
	}
	return m
}

func r260wbChatContent(t *testing.T, m map[string]any, msgIdx int) []any {
	t.Helper()
	msgs, ok := m["messages"].([]any)
	if !ok || len(msgs) <= msgIdx {
		t.Fatalf("chat messages missing: %+v", m)
	}
	parts, ok := msgs[msgIdx].(map[string]any)["content"].([]any)
	if !ok {
		t.Fatalf("chat content collapsed or non-array (breakpoint lost): %T %+v", msgs[msgIdx].(map[string]any)["content"], msgs[msgIdx])
	}
	return parts
}

func r260wbResponsesMessageContent(t *testing.T, m map[string]any) []any {
	t.Helper()
	items, ok := m["input"].([]any)
	if !ok {
		t.Fatalf("responses input is not an item array: %+v", m["input"])
	}
	for _, it := range items {
		im, ok := it.(map[string]any)
		if !ok || im["type"] != "message" {
			continue
		}
		if parts, ok := im["content"].([]any); ok {
			return parts
		}
		t.Fatalf("responses message content not an array: %+v", im)
	}
	t.Fatalf("no message item in responses input: %+v", m)
	return nil
}

func r260wbAssertPCB(t *testing.T, part map[string]any, wantTTL string) {
	t.Helper()
	pcb, ok := part["prompt_cache_breakpoint"].(map[string]any)
	if !ok {
		t.Fatalf("part lost prompt_cache_breakpoint: %+v", part)
	}
	if pcb["mode"] != "explicit" {
		t.Errorf("prompt_cache_breakpoint mode = %v, want explicit", pcb["mode"])
	}
	if wantTTL == "" {
		if _, has := pcb["ttl"]; has {
			t.Errorf("prompt_cache_breakpoint invented ttl: %+v", pcb)
		}
	} else if pcb["ttl"] != wantTTL {
		t.Errorf("prompt_cache_breakpoint ttl = %v, want %s", pcb["ttl"], wantTTL)
	}
}

func TestR260WBChatPromptCacheBreakpointRoundTripAndResponses(t *testing.T) {
	body := `{"model":"gpt-5.6","max_tokens":128,"messages":[{"role":"user","content":[
		{"type":"text","text":"prefix-a","prompt_cache_breakpoint":{"mode":"explicit"}},
		{"type":"text","text":"prefix-b","prompt_cache_breakpoint":{"mode":"explicit","ttl":"12h"}},
		{"type":"image_url","image_url":{"url":"https://example.com/wx.png"},"prompt_cache_breakpoint":{"mode":"explicit","ttl":"30m"}}
	]}]}`
	req := r260wbDecode(t, "chat_completions", body)
	parts := r260wbChatContent(t, r260wbEncodeMap(t, "chat_completions", req.Clone()), 0)
	if len(parts) != 3 {
		t.Fatalf("expected 3 chat parts, got %d", len(parts))
	}
	r260wbAssertPCB(t, parts[0].(map[string]any), "")
	r260wbAssertPCB(t, parts[1].(map[string]any), "12h")
	r260wbAssertPCB(t, parts[2].(map[string]any), "30m")

	rparts := r260wbResponsesMessageContent(t, r260wbEncodeMap(t, "responses", req.Clone()))
	if len(rparts) != 3 {
		t.Fatalf("chat->responses expected 3 parts, got %d", len(rparts))
	}
	p0 := rparts[0].(map[string]any)
	if p0["type"] != "input_text" {
		t.Errorf("expected input_text part, got %+v", p0)
	}
	r260wbAssertPCB(t, p0, "")
	r260wbAssertPCB(t, rparts[1].(map[string]any), "12h")
	r260wbAssertPCB(t, rparts[2].(map[string]any), "30m")

	for _, name := range []string{"chat_completions", "responses"} {
		oc, _ := codec.Outbound(name)
		for _, n := range codec.DescribeLossy(req, name, oc.Caps()) {
			if strings.Contains(n, "prompt_cache_breakpoint") {
				t.Errorf("%s supports prompt_cache_breakpoint natively but reported loss: %s", name, n)
			}
		}
	}
}

func TestR260WBResponsesPromptCacheBreakpointRoundTripAndChat(t *testing.T) {
	body := `{"model":"gpt-5.6","max_output_tokens":128,"input":[{"type":"message","role":"user","content":[
		{"type":"input_text","text":"alpha","prompt_cache_breakpoint":{"mode":"explicit","ttl":"12h"}},
		{"type":"input_file","filename":"wx.pdf","file_data":"data:application/pdf;base64,AAAA","prompt_cache_breakpoint":{"mode":"explicit","ttl":"30m"}}
	]}]}`
	req := r260wbDecode(t, "responses", body)
	rparts := r260wbResponsesMessageContent(t, r260wbEncodeMap(t, "responses", req.Clone()))
	if len(rparts) != 2 {
		t.Fatalf("responses roundtrip expected 2 parts, got %d", len(rparts))
	}
	r260wbAssertPCB(t, rparts[0].(map[string]any), "12h")
	r260wbAssertPCB(t, rparts[1].(map[string]any), "30m")

	cparts := r260wbChatContent(t, r260wbEncodeMap(t, "chat_completions", req.Clone()), 0)
	if len(cparts) != 2 {
		t.Fatalf("responses->chat expected 2 parts, got %d", len(cparts))
	}
	r260wbAssertPCB(t, cparts[0].(map[string]any), "12h")
	r260wbAssertPCB(t, cparts[1].(map[string]any), "30m")

	for _, target := range []string{"anthropic", "gemini"} {
		oc, _ := codec.Outbound(target)
		notes := strings.Join(codec.DescribeLossy(req, target, oc.Caps()), "; ")
		if !strings.Contains(notes, "prompt_cache_breakpoint") || !strings.Contains(notes, "dropped") {
			t.Errorf("%s should report dropped prompt_cache_breakpoint, got: %s", target, notes)
		}
		if strings.Contains(string(r260wbEncodeBody(t, target, req.Clone())), "prompt_cache_breakpoint") {
			t.Errorf("%s leaked prompt_cache_breakpoint wire key", target)
		}
	}
}

func TestR260WBPositivePromptCacheBreakpointAbsentUnchanged(t *testing.T) {
	body := `{"model":"gpt-5.6","max_tokens":64,"messages":[{"role":"user","content":[{"type":"text","text":"a"},{"type":"text","text":"b"}]}]}`
	req := r260wbDecode(t, "chat_completions", body)
	m := r260wbEncodeMap(t, "chat_completions", req.Clone())
	msg0 := m["messages"].([]any)[0].(map[string]any)
	if msg0["content"] != "ab" {
		t.Errorf("plain text-only chat content must still collapse to string, got: %+v", msg0["content"])
	}
	rparts := r260wbResponsesMessageContent(t, r260wbEncodeMap(t, "responses", r260wbDecode(t, "responses", `{"model":"gpt-5.6","input":"hi"}`)))
	for _, rp := range rparts {
		if _, ok := rp.(map[string]any)["prompt_cache_breakpoint"]; ok {
			t.Errorf("prompt_cache_breakpoint invented when absent: %+v", rp)
		}
	}
	for _, name := range []string{"anthropic", "chat_completions", "responses", "gemini"} {
		oc, _ := codec.Outbound(name)
		for _, n := range codec.DescribeLossy(req, name, oc.Caps()) {
			if strings.Contains(n, "prompt_cache_breakpoint") {
				t.Errorf("%s: unexpected prompt_cache_breakpoint note when absent: %s", name, n)
			}
		}
	}
}
