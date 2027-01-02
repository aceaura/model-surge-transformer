// Placement: backend/codec/r542e4b_fallbacks_test.go
// Package clause: package codec_test
//
// Lane B: anthropic 2.25.0 beta server-side refusal-fallback configuration
// (official beta message_create_params.fallbacks:210, BetaFallbacksParam =
// Union[Iterable[BetaFallbackParam], Literal["default"]]: an ordered list of
// substitute-model entries [{model,...}] tried when the requested model declines
// for policy reasons, or the string "default" requesting the server-defined
// default chain; sent with anthropic-beta: server-side-fallback-2026-07-01).
// Without the configuration a declined request stays declined. ir.Request has no
// fallbacks slot, wireRequest does not model the key, json.Unmarshal silently
// swallows it, the anthropic->anthropic roundtrip evaporates it, and no
// DecodeNotes report it. Fix is request-side note-only (ResumptionDropNote-style
// DecodeNotes channel): real payload (non-empty candidate chain or "default")
// reported; empty array / shell entries / absent / null / malformed silent (rule a).
//
// Run: go test ./codec -run TestR542E4B -count=1 -v
// Pre-fix: TestR542E4BFallbacks{List,Default}Noted core assertions FAIL (no note
// at runtime); controls (empty/null/absent/shell/malformed silent, wire unchanged)
// PASS. Post-fix: all PASS.
package codec_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// e4bDecode decodes an anthropic request body, returning IR and request-side notes.
func e4bDecode(t *testing.T, body string) (*ir.Request, []string) {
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

// e4bFallbacksNote finds the refusal-fallback configuration drop note.
func e4bFallbacksNote(notes []string) string {
	for _, n := range notes {
		if strings.Contains(n, "refusal-fallback configuration") && strings.Contains(n, "fallbacks") {
			return n
		}
	}
	return ""
}

// TestR542E4BFallbacksListNoted is a core failing assertion: an explicit
// substitute-model chain must emit one refusal-fallback drop note. Pre-fix FAIL.
func TestR542E4BFallbacksListNoted(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,` +
		`"fallbacks":[{"model":"claude-opus-4-6"},{"model":"claude-sonnet-4-5","max_tokens":4096}],` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := e4bDecode(t, body)
	if e4bFallbacksNote(notes) == "" {
		t.Fatalf("fallbacks candidate chain present but no refusal-fallback drop note; notes=%v", notes)
	}
}

// TestR542E4BFallbacksDefaultNoted is a core failing assertion: the "default"
// string form (server-defined default chain, explicit opt-in) must also emit the
// note. Pre-fix FAIL.
func TestR542E4BFallbacksDefaultNoted(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"fallbacks":"default",` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := e4bDecode(t, body)
	if e4bFallbacksNote(notes) == "" {
		t.Fatalf("fallbacks \"default\" present but no note; notes=%v", notes)
	}
}

// TestR542E4BFallbacksEmptySilent is a control: the empty array disables fallback
// (semantically equal to absent) and must stay silent (rule a). PASS both sides.
func TestR542E4BFallbacksEmptySilent(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"fallbacks":[],` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := e4bDecode(t, body)
	if n := e4bFallbacksNote(notes); n != "" {
		t.Fatalf("fallbacks empty array wrongly noted: %q", n)
	}
}

// TestR542E4BFallbacksNullSilent is a control: explicit null equals absent.
// PASS both sides.
func TestR542E4BFallbacksNullSilent(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"fallbacks":null,` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := e4bDecode(t, body)
	if n := e4bFallbacksNote(notes); n != "" {
		t.Fatalf("fallbacks null wrongly noted: %q", n)
	}
}

// TestR542E4BFallbacksAbsentSilent is a control: absent fallbacks stays silent.
// PASS both sides.
func TestR542E4BFallbacksAbsentSilent(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"messages":[{"role":"user","content":"hi"}]}`
	_, notes := e4bDecode(t, body)
	if n := e4bFallbacksNote(notes); n != "" {
		t.Fatalf("absent fallbacks wrongly noted: %q", n)
	}
}

// TestR542E4BFallbacksShellEntriesSilent is a control: entries without the
// required model key carry no substitute-model declaration; an array of such
// shells is not payload (rule a). PASS both sides.
func TestR542E4BFallbacksShellEntriesSilent(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"fallbacks":[{}],` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := e4bDecode(t, body)
	if n := e4bFallbacksNote(notes); n != "" {
		t.Fatalf("fallbacks shell entries wrongly noted: %q", n)
	}
}

// TestR542E4BFallbacksMalformedSilent is a control: unknown string / non-array
// non-string malformed values are not payload, no new rejection path, no note.
// PASS both sides.
func TestR542E4BFallbacksMalformedSilent(t *testing.T) {
	for _, frag := range []string{`"fallbacks":"bogus",`, `"fallbacks":42,`, `"fallbacks":{"model":"claude-opus-4-6"},`} {
		body := `{"model":"claude-sonnet-4-5","max_tokens":2048,` + frag +
			`"messages":[{"role":"user","content":"hi"}]}`
		_, notes := e4bDecode(t, body)
		if n := e4bFallbacksNote(notes); n != "" {
			t.Fatalf("malformed fallbacks wrongly noted: %q", n)
		}
	}
}

// TestR542E4BFallbacksWireUnchanged is a control: the note-only fix never writes
// fallbacks back to the wire; model/messages stay faithful. PASS both sides.
func TestR542E4BFallbacksWireUnchanged(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,` +
		`"fallbacks":[{"model":"claude-opus-4-6"}],` +
		`"messages":[{"role":"user","content":"hi"}]}`
	req, _ := e4bDecode(t, body)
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
	if strings.Contains(string(enc), `"fallbacks"`) {
		t.Fatalf("note-only fix must not write fallbacks to the wire: %s", enc)
	}
	if !strings.Contains(string(enc), `"model":"claude-sonnet-4-5"`) {
		t.Fatalf("model not preserved: %s", enc)
	}
}
