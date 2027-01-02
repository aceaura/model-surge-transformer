// Placement: backend/codec/r545f4c_billing_policy_test.go
// Package clause: package codec_test
//
// Lane C: anthropic 2.25.0 beta top-level billing policy (official beta
// message_create_params.billing_policy:135, BetaBillingPolicyParam:
// {"type":"billing_policy","bill_to":"user_profile"|"self"}, with anthropic-beta:
// user-profiles-billing-2026-10-01). bill_to=user_profile bills the customer behind
// the user profile named in the anthropic-user-profile-id header (rejecting the
// request rather than billing the caller if the customer has not linked/authorized);
// bill_to=self is the default, semantically equal to omitted. ir.Request has no
// billing_policy slot, the anthropic->anthropic roundtrip evaporates it, and no
// DecodeNotes report it. Fix is request-side note-only: real payload
// (type==billing_policy AND bill_to==user_profile) reported; self (explicit default)
// / empty shell / absent / null / unknown type silent (rule a).
//
// Run: go test ./codec -run TestR545F4C -count=1 -v
// Pre-fix: TestR545F4CBillingUserProfileNoted core assertion FAIL; controls
// (self/billto-absent/empty/null/absent/bad-type silent, wire unchanged) PASS.
// Post-fix: all PASS.
package codec_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// f4cDecode decodes an anthropic request body, returning IR and request-side notes.
func f4cDecode(t *testing.T, body string) (*ir.Request, []string) {
	t.Helper()
	ic, ok := codec.Inbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("anthropic inbound missing")
	}
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	return req, req.DecodeNotes
}

// f4cBillingNote finds the billing-policy drop note.
func f4cBillingNote(notes []string) string {
	for _, n := range notes {
		if strings.Contains(n, "billing policy") && strings.Contains(n, "billing_policy") {
			return n
		}
	}
	return ""
}

// TestR545F4CBillingUserProfileNoted is a core failing assertion:
// billing_policy {"type":"billing_policy","bill_to":"user_profile"} must emit one
// billing-policy drop note. Pre-fix: zero notes, FAIL.
func TestR545F4CBillingUserProfileNoted(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,` +
		`"billing_policy":{"type":"billing_policy","bill_to":"user_profile"},` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := f4cDecode(t, body)
	if f4cBillingNote(notes) == "" {
		t.Fatalf("billing_policy user_profile present but no drop note; notes=%v", notes)
	}
}

// TestR545F4CBillingSelfSilent is a control: bill_to=self is the explicit default,
// semantically equal to omitted (rule a default-equivalent silence). PASS both sides.
func TestR545F4CBillingSelfSilent(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,` +
		`"billing_policy":{"type":"billing_policy","bill_to":"self"},` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := f4cDecode(t, body)
	if n := f4cBillingNote(notes); n != "" {
		t.Fatalf("billing_policy self (default) wrongly noted: %q", n)
	}
}

// TestR545F4CBillingBillToAbsentSilent is a control: type==billing_policy without
// bill_to falls to the default self and must stay silent. PASS both sides.
func TestR545F4CBillingBillToAbsentSilent(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"billing_policy":{"type":"billing_policy"},` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := f4cDecode(t, body)
	if n := f4cBillingNote(notes); n != "" {
		t.Fatalf("billing_policy bill_to absent (default self) wrongly noted: %q", n)
	}
}

// TestR545F4CBillingEmptyShellSilent is a control: the empty object shell {} carries
// no billing declaration and must stay silent (rule a). PASS both sides.
func TestR545F4CBillingEmptyShellSilent(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"billing_policy":{},` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := f4cDecode(t, body)
	if n := f4cBillingNote(notes); n != "" {
		t.Fatalf("billing_policy empty shell wrongly noted: %q", n)
	}
}

// TestR545F4CBillingNullSilent is a control: explicit null equals absent. PASS both sides.
func TestR545F4CBillingNullSilent(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"billing_policy":null,` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := f4cDecode(t, body)
	if n := f4cBillingNote(notes); n != "" {
		t.Fatalf("billing_policy null wrongly noted: %q", n)
	}
}

// TestR545F4CBillingAbsentSilent is a control: absent billing_policy stays silent.
// PASS both sides.
func TestR545F4CBillingAbsentSilent(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"messages":[{"role":"user","content":"hi"}]}`
	_, notes := f4cDecode(t, body)
	if n := f4cBillingNote(notes); n != "" {
		t.Fatalf("absent billing_policy wrongly noted: %q", n)
	}
}

// TestR545F4CBillingBadTypeSilent is a control: unknown type / non-object malformed
// values are not payload, no new rejection path, no note. PASS both sides.
func TestR545F4CBillingBadTypeSilent(t *testing.T) {
	for _, frag := range []string{
		`"billing_policy":{"type":"bogus","bill_to":"user_profile"},`,
		`"billing_policy":"user_profile",`,
		`"billing_policy":42,`,
	} {
		body := `{"model":"claude-sonnet-4-5","max_tokens":2048,` + frag +
			`"messages":[{"role":"user","content":"hi"}]}`
		_, notes := f4cDecode(t, body)
		if n := f4cBillingNote(notes); n != "" {
			t.Fatalf("malformed billing_policy wrongly noted: %q", n)
		}
	}
}

// TestR545F4CBillingWireUnchanged is a control: the note-only fix never writes the
// billing policy back to the wire; model/messages stay faithful. PASS both sides.
func TestR545F4CBillingWireUnchanged(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,` +
		`"billing_policy":{"type":"billing_policy","bill_to":"user_profile"},` +
		`"messages":[{"role":"user","content":"hi"}]}`
	req, _ := f4cDecode(t, body)
	oc, ok := codec.Outbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("anthropic outbound missing")
	}
	le, ok := oc.(codec.LossyEncoder)
	if !ok {
		t.Fatal("anthropic outbound not lossy")
	}
	enc, _, err := le.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy: %v", err)
	}
	if strings.Contains(string(enc), `"billing_policy"`) {
		t.Fatalf("note-only fix must not write billing_policy to the wire: %s", enc)
	}
	if !strings.Contains(string(enc), `"model":"claude-sonnet-4-5"`) {
		t.Fatalf("model not preserved: %s", enc)
	}
}
