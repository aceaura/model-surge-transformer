// Candidate B: Gemini/Vertex usageMetadata.trafficType response service-tier echo.
// Package: codec_test
// Placement path (new file, relative to backend/): codec/r242s_candidateB_test.go
// Run from backend/: go test ./codec -run '^TestR242SB' -count=1 -v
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

func r242sbRespFromUpstream(t *testing.T, upstreamJSON string) *ir.Response {
	t.Helper()
	oc, ok := codec.Outbound(codec.ProtocolGemini)
	if !ok {
		t.Fatal("gemini outbound not registered")
	}
	resp, err := oc.DecodeResponse([]byte(upstreamJSON))
	if err != nil {
		t.Fatalf("gemini DecodeResponse: %v", err)
	}
	return resp
}

func r242sbClientBody(t *testing.T, proto string, resp *ir.Response) map[string]any {
	t.Helper()
	ic, ok := codec.Inbound(proto)
	if !ok {
		t.Fatalf("inbound %q not registered", proto)
	}
	body, err := ic.EncodeResponse(resp)
	if err != nil {
		t.Fatalf("%s EncodeResponse: %v", proto, err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("decode client JSON: %v", err)
	}
	return m
}

func TestR242SBTrafficTypeFlexToGeminiEcho(t *testing.T) {
	resp := r242sbRespFromUpstream(t,
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":3,"totalTokenCount":13,"trafficType":"ON_DEMAND_FLEX"}}`)
	if resp.ServiceTier != "flex" {
		t.Fatalf("IR ServiceTier = %q, want flex from ON_DEMAND_FLEX", resp.ServiceTier)
	}
	m := r242sbClientBody(t, codec.ProtocolGemini, resp)
	um, _ := m["usageMetadata"].(map[string]any)
	if um["serviceTier"] != "flex" {
		t.Fatalf("Gemini client usageMetadata.serviceTier = %v, want flex: %v", um["serviceTier"], m)
	}
}

func TestR242SBTrafficTypeSnakePriorityPrecedence(t *testing.T) {
	resp := r242sbRespFromUpstream(t,
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":3,"totalTokenCount":13,"serviceTier":"standard","traffic_type":"ON_DEMAND_PRIORITY"}}`)
	if resp.ServiceTier != "priority" {
		t.Fatalf("IR ServiceTier = %q, want priority from snake traffic_type taking precedence over standard", resp.ServiceTier)
	}
	m := r242sbClientBody(t, codec.ProtocolChatCompletions, resp)
	if m["service_tier"] != "priority" {
		t.Fatalf("chat client service_tier = %v, want priority", m["service_tier"])
	}
}

func TestR242SBTrafficTypeOnDemandToDefaultTier(t *testing.T) {
	resp := r242sbRespFromUpstream(t,
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":3,"totalTokenCount":13,"trafficType":"ON_DEMAND"}}`)
	if resp.ServiceTier != "default" {
		t.Fatalf("IR ServiceTier = %q, want default from ON_DEMAND", resp.ServiceTier)
	}
	m := r242sbClientBody(t, codec.ProtocolGemini, resp)
	um, _ := m["usageMetadata"].(map[string]any)
	if um["serviceTier"] != "standard" {
		t.Fatalf("Gemini serviceTier for ON_DEMAND = %v, want standard", um["serviceTier"])
	}
}

func TestR242SBPositiveServiceTierOnlyUnchanged(t *testing.T) {
	resp := r242sbRespFromUpstream(t,
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":3,"totalTokenCount":13,"serviceTier":"flex"}}`)
	if resp.ServiceTier != "flex" {
		t.Fatalf("serviceTier flex = %q, want flex", resp.ServiceTier)
	}
	resp2 := r242sbRespFromUpstream(t,
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":3,"totalTokenCount":13,"serviceTier":"unspecified"}}`)
	if resp2.ServiceTier != "" {
		t.Fatalf("unspecified should normalize to empty, got %q", resp2.ServiceTier)
	}
}

func TestR242SBPositiveUnknownTrafficTypeFallsBack(t *testing.T) {
	resp := r242sbRespFromUpstream(t,
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":3,"totalTokenCount":13,"trafficType":"PROVISIONED_THROUGHPUT","serviceTier":"priority"}}`)
	if resp.ServiceTier != "priority" {
		t.Fatalf("unmapped trafficType should fall back to serviceTier priority, got %q", resp.ServiceTier)
	}
	resp2 := r242sbRespFromUpstream(t,
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":3,"totalTokenCount":13}}`)
	if strings.TrimSpace(resp2.ServiceTier) != "" {
		t.Fatalf("no tier echo should stay empty, got %q", resp2.ServiceTier)
	}
}
