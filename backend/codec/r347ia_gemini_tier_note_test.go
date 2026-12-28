// Placement: backend/codec/r347ia_gemini_tier_note_test.go
// package codec_test
//
// Lane A (R347IA): cross-family service_tier drop diagnostics must be honest.
// Gemini DOES have a request-level serviceTier slot (google-genai
// GenerateContentConfig.service_tier, enum unspecified/flex/standard/priority).
// When a client's tier is outside that enum (auto/scale/fast/ultrafast), the
// outbound drop note previously claimed "no service tier parameter", falsely
// telling the reader Gemini cannot express service tiers at all. The accurate
// reason is "the target protocol's tier set has no equivalent" (the slot exists,
// the value does not fit), with the tier value echoed. These tests pin the
// honest note; the mappable-tier control pins that expressible tiers are still
// delivered without a drop note.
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

func r347iaGeminiEncode(t *testing.T, tier string) (map[string]any, []string) {
	t.Helper()
	req := &ir.Request{Model: "gemini-2.5-flash", MaxTokens: 16, ServiceTier: tier,
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}}}
	oc, ok := codec.Outbound(codec.ProtocolGemini)
	if !ok {
		t.Fatal("gemini outbound missing")
	}
	body, notes, err := oc.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	return m, notes
}

// TestR347IAGeminiUnmappableTierNoteIsHonest asserts that a tier outside
// Gemini's request enum is reported as "no equivalent in the tier set" (the
// slot exists) rather than the false "no service tier parameter", and that the
// tier value is echoed so the reader can locate the offending request field.
func TestR347IAGeminiUnmappableTierNoteIsHonest(t *testing.T) {
	for _, tier := range []string{"auto", "scale", "fast", "ultrafast"} {
		m, notes := r347iaGeminiEncode(t, tier)
		if _, ok := m["serviceTier"]; ok {
			t.Errorf("tier %q must not be written as Gemini serviceTier: %v", tier, m)
		}
		joined := strings.Join(notes, "\n")
		if !strings.Contains(joined, "dropped service_tier") {
			t.Errorf("tier %q: expected a service_tier drop note, got %v", tier, notes)
		}
		if strings.Contains(joined, "no service tier parameter") {
			t.Errorf("tier %q: note falsely claims Gemini has no service tier parameter (it has serviceTier): %v", tier, notes)
		}
		if !strings.Contains(joined, "tier set has no equivalent") {
			t.Errorf("tier %q: note should say the tier set has no equivalent, got %v", tier, notes)
		}
		if !strings.Contains(joined, `"`+tier+`"`) {
			t.Errorf("tier %q: note should echo the tier value, got %v", tier, notes)
		}
	}
}

// TestR347IAGeminiMappableTierStillDelivered is the positive control: tiers in
// Gemini's enum are delivered as serviceTier with no drop note (unchanged).
func TestR347IAGeminiMappableTierStillDelivered(t *testing.T) {
	for _, c := range []struct{ tier, want string }{
		{"flex", "flex"}, {"priority", "priority"}, {"standard", "standard"},
	} {
		m, notes := r347iaGeminiEncode(t, c.tier)
		if m["serviceTier"] != c.want {
			t.Errorf("tier %q: Gemini serviceTier = %v, want %q", c.tier, m["serviceTier"], c.want)
		}
		if strings.Contains(strings.Join(notes, "\n"), "service_tier") {
			t.Errorf("tier %q: mappable tier wrongly reported: %v", c.tier, notes)
		}
	}
}
