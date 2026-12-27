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

func r260wcDecode(t *testing.T, body string) *ir.Request {
	t.Helper()
	ic, ok := codec.Inbound("anthropic")
	if !ok {
		t.Fatal("anthropic inbound missing")
	}
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("anthropic DecodeRequest: %v", err)
	}
	return req
}

func r260wcEncodeMap(t *testing.T, proto string, req *ir.Request) map[string]any {
	t.Helper()
	oc, ok := codec.Outbound(proto)
	if !ok {
		t.Fatalf("outbound %q missing", proto)
	}
	body, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("%s EncodeRequest: %v", proto, err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("unmarshal %s body: %v", proto, err)
	}
	return m
}

func TestR260WCAnthropicSpeedRoundTripAndBetaHeader(t *testing.T) {
	req := r260wcDecode(t, `{"model":"claude-opus-5","max_tokens":256,"messages":[{"role":"user","content":"hi"}],"speed":"fast"}`)
	m := r260wcEncodeMap(t, "anthropic", req.Clone())
	if m["speed"] != "fast" {
		t.Fatalf("same-family anthropic roundtrip dropped speed: %+v", m)
	}
	oc, _ := codec.Outbound("anthropic")
	if lo, ok := oc.(codec.LossyEncoder); ok {
		_, notes, err := lo.EncodeRequestLossy(req)
		if err != nil {
			t.Fatalf("anthropic EncodeRequestLossy: %v", err)
		}
		for _, n := range notes {
			if strings.Contains(n, "speed") {
				t.Errorf("anthropic same-family speed emitted loss note: %s", n)
			}
		}
	}
	de, ok := oc.(codec.DeclarationEncoder)
	if !ok {
		t.Fatal("anthropic outbound must implement DeclarationEncoder")
	}
	h := de.DeclarationHeaders(codec.Declarations{Betas: []string{"fast-mode-2026-02-01"}})
	if !strings.Contains(h["anthropic-beta"], "fast-mode-2026-02-01") {
		t.Errorf("client declared fast-mode-2026-02-01 beta token was dropped: %+v", h)
	}
}

func TestR260WCAnthropicSpeedStandardAndCrossFamilyNote(t *testing.T) {
	std := r260wcDecode(t, `{"model":"claude-opus-5","max_tokens":64,"messages":[{"role":"user","content":"hi"}],"speed":"standard"}`)
	if m := r260wcEncodeMap(t, "anthropic", std); m["speed"] != "standard" {
		t.Errorf("speed=standard was not roundtripped to anthropic: %+v", m)
	}
	fast := r260wcDecode(t, `{"model":"claude-opus-5","max_tokens":64,"messages":[{"role":"user","content":"hi"}],"speed":"fast"}`)
	for _, target := range []string{"chat_completions", "responses", "gemini"} {
		oc, _ := codec.Outbound(target)
		notes := strings.Join(codec.DescribeLossy(fast, target, oc.Caps()), "; ")
		if !strings.Contains(notes, "speed") || !strings.Contains(notes, "dropped") {
			t.Errorf("%s: expected dropped speed loss note, got: %s", target, notes)
		}
		if m := r260wcEncodeMap(t, target, fast.Clone()); m["speed"] != nil {
			t.Errorf("%s: unsupported top-level speed key leaked into request: %+v", target, m)
		}
	}
}

func TestR260WCPositiveAnthropicSpeedAbsentUnchanged(t *testing.T) {
	req := r260wcDecode(t, `{"model":"claude-opus-5","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`)
	if m := r260wcEncodeMap(t, "anthropic", req); m["speed"] != nil {
		t.Errorf("speed invented when client did not supply it: %+v", m)
	}
	for _, name := range []string{"anthropic", "chat_completions", "responses", "gemini"} {
		oc, _ := codec.Outbound(name)
		for _, n := range codec.DescribeLossy(req, name, oc.Caps()) {
			if strings.Contains(n, "speed") {
				t.Errorf("%s: unexpected speed loss note when absent: %s", name, n)
			}
		}
	}
}
