// Candidate A: Gemini request-level serviceTier (camel/snake) and cross-family mapping.
// Package: codec_test
// Placement path (new file, relative to backend/): codec/r242s_candidateA_test.go
// Run from backend/: go test ./codec -run '^TestR242SA' -count=1 -v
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

func r242saDecode(t *testing.T, proto, body string) *ir.Request {
	t.Helper()
	ic, ok := codec.Inbound(proto)
	if !ok {
		t.Fatalf("inbound %q not registered", proto)
	}
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("%s decode: %v", proto, err)
	}
	return req
}

func r242saEncodeLossy(t *testing.T, proto string, req *ir.Request) (map[string]any, []string, string) {
	t.Helper()
	oc, ok := codec.Outbound(proto)
	if !ok {
		t.Fatalf("outbound %q not registered", proto)
	}
	le, ok := oc.(codec.LossyEncoder)
	if !ok {
		t.Fatalf("%s does not implement LossyEncoder", proto)
	}
	body, notes, err := le.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("%s EncodeRequestLossy: %v", proto, err)
	}
	plain, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("%s EncodeRequest: %v", proto, err)
	}
	if string(plain) != string(body) {
		t.Fatalf("EncodeRequest and EncodeRequestLossy bytes differ for %s", proto)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("decode encoded JSON: %v", err)
	}
	return m, notes, string(body)
}

func r242saJoined(notes []string) string { return strings.Join(notes, "\n") }

func TestR242SAChatFlexToGeminiRequest(t *testing.T) {
	req := r242saDecode(t, codec.ProtocolChatCompletions,
		`{"model":"gemini-2.5-flash","messages":[{"role":"user","content":"hi"}],"service_tier":"flex"}`)
	m, notes, raw := r242saEncodeLossy(t, codec.ProtocolGemini, req)
	if got := m["serviceTier"]; got != "flex" {
		t.Fatalf("Gemini top-level serviceTier = %v, want flex; body=%s", got, raw)
	}
	if strings.Contains(r242saJoined(notes), "dropped service_tier") {
		t.Fatalf("mappable service_tier=flex reported dropped: %v", notes)
	}
	if _, ok := m["generationConfig"].(map[string]any)["serviceTier"]; ok {
		t.Fatalf("serviceTier wrongly nested under generationConfig: %s", raw)
	}
}

func TestR242SAResponsesPriorityToGeminiRequest(t *testing.T) {
	req := r242saDecode(t, codec.ProtocolResponses,
		`{"model":"gemini-2.5-flash","input":"hi","service_tier":"priority"}`)
	m, notes, raw := r242saEncodeLossy(t, codec.ProtocolGemini, req)
	if got := m["serviceTier"]; got != "priority" {
		t.Fatalf("Gemini top-level serviceTier = %v, want priority; body=%s", got, raw)
	}
	if strings.Contains(r242saJoined(notes), "dropped service_tier") {
		t.Fatalf("mappable service_tier=priority reported dropped: %v", notes)
	}
}

func TestR242SAGeminiInboundCamelServiceTier(t *testing.T) {
	req := r242saDecode(t, codec.ProtocolGemini,
		`{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"text":"hi"}]}],"serviceTier":"flex"}`)
	if req.ServiceTier != "flex" {
		t.Fatalf("IR ServiceTier = %q, want flex from camelCase serviceTier", req.ServiceTier)
	}
	m, _, raw := r242saEncodeLossy(t, codec.ProtocolGemini, req)
	if m["serviceTier"] != "flex" {
		t.Fatalf("same-family Gemini serviceTier lost: %s", raw)
	}
}

func TestR242SAGeminiInboundSnakeServiceTier(t *testing.T) {
	req := r242saDecode(t, codec.ProtocolGemini,
		`{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"text":"hi"}]}],"service_tier":"priority"}`)
	if req.ServiceTier != "priority" {
		t.Fatalf("IR ServiceTier = %q, want priority from protojson snake_case service_tier", req.ServiceTier)
	}
	m, _, raw := r242saEncodeLossy(t, codec.ProtocolGemini, req)
	if m["serviceTier"] != "priority" {
		t.Fatalf("snake_case service_tier did not re-encode to serviceTier: %s", raw)
	}
}

func TestR242SAPositiveAutoStillReportedOnGemini(t *testing.T) {
	req := r242saDecode(t, codec.ProtocolChatCompletions,
		`{"model":"gemini-2.5-flash","messages":[{"role":"user","content":"hi"}],"service_tier":"auto"}`)
	m, notes, raw := r242saEncodeLossy(t, codec.ProtocolGemini, req)
	if _, ok := m["serviceTier"]; ok {
		t.Fatalf("auto must not be written as Gemini serviceTier: %s", raw)
	}
	if !strings.Contains(r242saJoined(notes), "dropped service_tier") {
		t.Fatalf("auto has no Gemini request enum and must still be reported dropped: %v", notes)
	}
}

func TestR242SAPositiveExistingTierMappingsIntact(t *testing.T) {
	req := r242saDecode(t, codec.ProtocolChatCompletions,
		`{"model":"gpt-5.5","messages":[{"role":"user","content":"hi"}],"service_tier":"priority"}`)
	m, notes, _ := r242saEncodeLossy(t, codec.ProtocolChatCompletions, req)
	if m["service_tier"] != "priority" || strings.Contains(r242saJoined(notes), "service_tier") {
		t.Fatalf("chat same-family priority changed: service_tier=%v notes=%v", m["service_tier"], notes)
	}
	_, aNotes, _ := r242saEncodeLossy(t, codec.ProtocolAnthropic, req)
	if !strings.Contains(r242saJoined(aNotes), "tier set has no equivalent") {
		t.Fatalf("anthropic priority mismatch note lost: %v", aNotes)
	}
}
