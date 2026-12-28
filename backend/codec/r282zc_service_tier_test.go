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

func r282zcGeminiReq(t *testing.T, tier string) *ir.Request {
	t.Helper()
	in, ok := codec.Inbound(codec.ProtocolGemini)
	if !ok {
		t.Fatal("no gemini inbound")
	}
	req, err := in.DecodeRequest([]byte(`{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"text":"hi"}]}],"serviceTier":"` + tier + `"}`))
	if err != nil {
		t.Fatalf("decode gemini request: %v", err)
	}
	return req
}

func r282zcEncodeReq(t *testing.T, proto string, req *ir.Request) (map[string]any, []string) {
	t.Helper()
	out, ok := codec.Outbound(proto)
	if !ok {
		t.Fatalf("no outbound %s", proto)
	}
	b, notes, err := out.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("encode %s request: %v", proto, err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m, notes
}

func TestR282ZCGeminiStandardTierToChatAndResponses(t *testing.T) {
	req := r282zcGeminiReq(t, "standard")
	if req.ServiceTier != "standard" {
		t.Fatalf("IR ServiceTier got %q, want standard", req.ServiceTier)
	}
	cm, _ := r282zcEncodeReq(t, codec.ProtocolChatCompletions, req)
	if cm["service_tier"] != "default" {
		t.Errorf("Chat service_tier got %#v, want default (standard is not an OpenAI request value)", cm["service_tier"])
	}
	rm, _ := r282zcEncodeReq(t, codec.ProtocolResponses, req)
	if rm["service_tier"] != "default" {
		t.Errorf("Responses service_tier got %#v, want default", rm["service_tier"])
	}
}

func TestR282ZCGeminiStandardTierToAnthropicNoFalseDrop(t *testing.T) {
	req := r282zcGeminiReq(t, "standard")
	am, notes := r282zcEncodeReq(t, codec.ProtocolAnthropic, req)
	if am["service_tier"] != "standard_only" {
		t.Errorf("Anthropic service_tier got %#v, want standard_only", am["service_tier"])
	}
	for _, n := range notes {
		if strings.Contains(n, "service_tier") {
			t.Errorf("false loss note for expressible tier: %s", n)
		}
	}
}

func TestR282ZCDirectMapServiceTierStandard(t *testing.T) {
	if got, ok := codec.MapServiceTier("standard", codec.ProtocolAnthropic); !ok || got != "standard_only" {
		t.Errorf("MapServiceTier(standard, anthropic) = %q, %v; want standard_only, true", got, ok)
	}
	if got, ok := codec.MapServiceTier("standard", codec.ProtocolChatCompletions); !ok || got != "default" {
		t.Errorf("MapServiceTier(standard, chat) = %q, %v; want default, true", got, ok)
	}
	if got, ok := codec.MapServiceTier("standard", codec.ProtocolResponses); !ok || got != "default" {
		t.Errorf("MapServiceTier(standard, responses) = %q, %v; want default, true", got, ok)
	}
}

func TestR282ZCPositiveStandardOnlyAndPriorityUnchanged(t *testing.T) {
	if got, ok := codec.MapServiceTier("standard_only", codec.ProtocolAnthropic); !ok || got != "standard_only" {
		t.Fatalf("standard_only->anthropic broken: %q %v", got, ok)
	}
	if got, ok := codec.MapServiceTier("priority", codec.ProtocolChatCompletions); !ok || got != "priority" {
		t.Fatalf("priority->chat broken: %q %v", got, ok)
	}
	if _, ok := codec.MapServiceTier("priority", codec.ProtocolAnthropic); ok {
		t.Fatalf("priority->anthropic must stay unmappable")
	}
	inA, _ := codec.Inbound(codec.ProtocolAnthropic)
	req, err := inA.DecodeRequest([]byte(`{"model":"claude-sonnet-4-5","max_tokens":64,"messages":[{"role":"user","content":"hi"}],"service_tier":"priority"}`))
	if err != nil {
		t.Fatalf("decode anthropic priority request: %v", err)
	}
	oc, _ := codec.Outbound(codec.ProtocolAnthropic)
	b, notes, err := oc.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if _, ok := m["service_tier"]; ok {
		t.Fatalf("priority leaked into anthropic wire: %v", m["service_tier"])
	}
	var sawDrop bool
	for _, n := range notes {
		if strings.Contains(n, "service_tier") && strings.Contains(n, "tier set has no equivalent") {
			sawDrop = true
		}
	}
	if !sawDrop {
		t.Fatalf("missing anthropic priority drop note: %v", notes)
	}
}

func TestR282ZCPositiveGeminiFlexAndStandardRoundtrip(t *testing.T) {
	flex := r282zcGeminiReq(t, "flex")
	cm, _ := r282zcEncodeReq(t, codec.ProtocolChatCompletions, flex)
	if cm["service_tier"] != "flex" {
		t.Fatalf("flex->chat changed: %#v", cm["service_tier"])
	}
	std := r282zcGeminiReq(t, "standard")
	gm, _ := r282zcEncodeReq(t, codec.ProtocolGemini, std)
	if gm["serviceTier"] != "standard" {
		t.Fatalf("Gemini standard same-family roundtrip changed: %#v", gm["serviceTier"])
	}
	gf, _ := r282zcEncodeReq(t, codec.ProtocolGemini, flex)
	if gf["serviceTier"] != "flex" {
		t.Fatalf("Gemini flex same-family roundtrip changed: %#v", gf["serviceTier"])
	}
}
