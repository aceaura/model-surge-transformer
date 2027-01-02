// Placement: backend/codec/r545f4b_fallback_credit_token_test.go
// Package clause: package codec_test
//
// Lane B: anthropic 2.25.0 beta top-level fallback-credit redemption token
// (official beta message_create_params.fallback_credit_token:188,
// FallbackCreditToken = Union[str, BetaFallbackCreditTokenParam]: bare string token
// or {"token":...,"mode":"strict"|"best_effort"} object; the object form requires
// anthropic-beta: fallback-credit-2026-07-01; the bare string and the mode-less
// object are equivalent, both select strict). The token comes from a prior
// refusal's stop_details.fallback_credit_token; carrying it on the retry bills the
// warm prefix's cache-creation tokens at the cache-read rate. The official
// fallbacks middleware injects the field on retries (lib/middleware/_fallbacks.py:1171)
// — self-INJECT that truly reaches the wire. ir.Request has no fallback_credit_token
// slot, the anthropic->anthropic roundtrip evaporates it, and no DecodeNotes report
// it. Fix is request-side note-only: real payload (non-empty token, bare or object)
// reported; empty string / empty shell / absent / null / malformed silent (rule a).
//
// Run: go test ./codec -run TestR545F4B -count=1 -v
// Pre-fix: TestR545F4BFallbackCredit{Bare,Object,ObjectStrict}Noted core assertions
// FAIL; controls (empty-string/empty-shell/null/absent silent, wire unchanged) PASS.
// Post-fix: all PASS.
package codec_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// f4bDecode decodes an anthropic request body, returning IR and request-side notes.
func f4bDecode(t *testing.T, body string) (*ir.Request, []string) {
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

// f4bCreditNote finds the fallback-credit-token drop note.
func f4bCreditNote(notes []string) string {
	for _, n := range notes {
		if strings.Contains(n, "fallback-credit redemption token") && strings.Contains(n, "fallback_credit_token") {
			return n
		}
	}
	return ""
}

// TestR545F4BFallbackCreditBareNoted is a core failing assertion: a non-empty bare
// string token must emit one fallback-credit drop note. Pre-fix: zero notes, FAIL.
func TestR545F4BFallbackCreditBareNoted(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"fallback_credit_token":"fct_01F4BCreditToken",` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := f4bDecode(t, body)
	if f4bCreditNote(notes) == "" {
		t.Fatalf("fallback_credit_token bare string present but no drop note; notes=%v", notes)
	}
}

// TestR545F4BFallbackCreditObjectNoted is a core failing assertion: the object form
// with a non-empty token (best_effort mode) must emit the note. Pre-fix: FAIL.
func TestR545F4BFallbackCreditObjectNoted(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,` +
		`"fallback_credit_token":{"token":"fct_01F4BCreditToken","mode":"best_effort"},` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := f4bDecode(t, body)
	if f4bCreditNote(notes) == "" {
		t.Fatalf("fallback_credit_token object present but no drop note; notes=%v", notes)
	}
}

// TestR545F4BFallbackCreditObjectStrictNoted is a core failing assertion: the
// mode-less / strict object form is equivalent to the bare string but still carries
// a real token, so it must emit the note. Pre-fix: FAIL.
func TestR545F4BFallbackCreditObjectStrictNoted(t *testing.T) {
	for _, frag := range []string{
		`"fallback_credit_token":{"token":"fct_01F4BCreditToken"},`,
		`"fallback_credit_token":{"token":"fct_01F4BCreditToken","mode":"strict"},`,
	} {
		body := `{"model":"claude-sonnet-4-5","max_tokens":2048,` + frag +
			`"messages":[{"role":"user","content":"hi"}]}`
		_, notes := f4bDecode(t, body)
		if f4bCreditNote(notes) == "" {
			t.Fatalf("fallback_credit_token strict/mode-less object present but no drop note; notes=%v", notes)
		}
	}
}

// TestR545F4BFallbackCreditEmptyStringSilent is a control: an empty bare string
// carries no token (rule a) and must stay silent. PASS both sides.
func TestR545F4BFallbackCreditEmptyStringSilent(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"fallback_credit_token":"",` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := f4bDecode(t, body)
	if n := f4bCreditNote(notes); n != "" {
		t.Fatalf("fallback_credit_token empty string wrongly noted: %q", n)
	}
}

// TestR545F4BFallbackCreditEmptyShellSilent is a control: an object shell without a
// non-empty token ({} / {"mode":"strict"} / {"token":""}) carries no redemption
// declaration and must stay silent (rule a). PASS both sides.
func TestR545F4BFallbackCreditEmptyShellSilent(t *testing.T) {
	for _, frag := range []string{
		`"fallback_credit_token":{},`,
		`"fallback_credit_token":{"mode":"strict"},`,
		`"fallback_credit_token":{"token":""},`,
	} {
		body := `{"model":"claude-sonnet-4-5","max_tokens":2048,` + frag +
			`"messages":[{"role":"user","content":"hi"}]}`
		_, notes := f4bDecode(t, body)
		if n := f4bCreditNote(notes); n != "" {
			t.Fatalf("fallback_credit_token empty shell wrongly noted: %q", n)
		}
	}
}

// TestR545F4BFallbackCreditNullSilent is a control: explicit null equals absent.
// PASS both sides.
func TestR545F4BFallbackCreditNullSilent(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"fallback_credit_token":null,` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := f4bDecode(t, body)
	if n := f4bCreditNote(notes); n != "" {
		t.Fatalf("fallback_credit_token null wrongly noted: %q", n)
	}
}

// TestR545F4BFallbackCreditAbsentSilent is a control: absent token stays silent.
// PASS both sides.
func TestR545F4BFallbackCreditAbsentSilent(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"messages":[{"role":"user","content":"hi"}]}`
	_, notes := f4bDecode(t, body)
	if n := f4bCreditNote(notes); n != "" {
		t.Fatalf("absent fallback_credit_token wrongly noted: %q", n)
	}
}

// TestR545F4BFallbackCreditWireUnchanged is a control: the note-only fix never
// writes the token back to the wire; model/messages stay faithful. PASS both sides.
func TestR545F4BFallbackCreditWireUnchanged(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"fallback_credit_token":"fct_01F4BCreditToken",` +
		`"messages":[{"role":"user","content":"hi"}]}`
	req, _ := f4bDecode(t, body)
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
	if strings.Contains(string(enc), `"fallback_credit_token"`) {
		t.Fatalf("note-only fix must not write fallback_credit_token to the wire: %s", enc)
	}
	if !strings.Contains(string(enc), `"model":"claude-sonnet-4-5"`) {
		t.Fatalf("model not preserved: %s", enc)
	}
}
