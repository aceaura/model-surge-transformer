// Placement: backend/codec/r545f4a_thread_test.go
// Package clause: package codec_test
//
// Lane A: anthropic 2.25.0 beta top-level server-held conversation thread
// (official beta message_create_params.thread:310, BetaMessageThreadParam:
// {"type":"create"} asks the server to hold this conversation's state under the
// response id; {"type":"continue","previous_message_id":...} resumes from a
// previous response so only the new turn's messages are sent). The official
// thread helper (lib/threads/_thread_state.py) settles the thread field per turn
// (first create, later continue) and auto-adds the message-threads-2026-08-12
// beta header — self-INJECT that truly reaches the wire. ir.Request has no thread
// slot, wireRequest does not model the key, json.Unmarshal silently swallows it,
// the anthropic->anthropic roundtrip evaporates it, and no DecodeNotes report it.
// Fix is request-side note-only (ResumptionDropNote-style DecodeNotes channel):
// real payload (type==create, or type==continue with non-empty previous_message_id)
// reported; empty shell / absent / null / unknown type / continue empty id silent
// (rule a).
//
// Run: go test ./codec -run TestR545F4A -count=1 -v
// Pre-fix: TestR545F4AThread{Create,Continue}Noted core assertions FAIL (no note
// at runtime); controls (empty-id/empty/null/absent/bad-type silent, wire
// unchanged) PASS. Post-fix: all PASS.
package codec_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// f4aDecode decodes an anthropic request body, returning IR and request-side notes.
func f4aDecode(t *testing.T, body string) (*ir.Request, []string) {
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

// f4aThreadNote finds the thread drop note.
func f4aThreadNote(notes []string) string {
	for _, n := range notes {
		if strings.Contains(n, "conversation thread") && strings.Contains(n, "thread") {
			return n
		}
	}
	return ""
}

// TestR545F4AThreadCreateNoted is a core failing assertion:
// thread {"type":"create"} must emit one thread drop note. Pre-fix: zero notes, FAIL.
func TestR545F4AThreadCreateNoted(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"thread":{"type":"create"},` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := f4aDecode(t, body)
	if f4aThreadNote(notes) == "" {
		t.Fatalf("thread create present but no thread drop note; notes=%v", notes)
	}
}

// TestR545F4AThreadContinueNoted is a core failing assertion:
// thread {"type":"continue","previous_message_id":...} must emit the note. Pre-fix: FAIL.
func TestR545F4AThreadContinueNoted(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,` +
		`"thread":{"type":"continue","previous_message_id":"msg_01F4AThreadPrev"},` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := f4aDecode(t, body)
	if f4aThreadNote(notes) == "" {
		t.Fatalf("thread continue present but no thread drop note; notes=%v", notes)
	}
}

// TestR545F4AThreadContinueEmptyIDSilent is a control: continue with an empty
// previous_message_id names no prior response (empty shell, rule a) and must stay
// silent. PASS both sides.
func TestR545F4AThreadContinueEmptyIDSilent(t *testing.T) {
	for _, frag := range []string{
		`"thread":{"type":"continue","previous_message_id":""},`,
		`"thread":{"type":"continue"},`,
	} {
		body := `{"model":"claude-sonnet-4-5","max_tokens":2048,` + frag +
			`"messages":[{"role":"user","content":"hi"}]}`
		_, notes := f4aDecode(t, body)
		if n := f4aThreadNote(notes); n != "" {
			t.Fatalf("thread continue empty id wrongly noted: %q", n)
		}
	}
}

// TestR545F4AThreadEmptyShellSilent is a control: the empty object shell {} carries
// no thread declaration and must stay silent (rule a). PASS both sides.
func TestR545F4AThreadEmptyShellSilent(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"thread":{},` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := f4aDecode(t, body)
	if n := f4aThreadNote(notes); n != "" {
		t.Fatalf("thread empty shell wrongly noted: %q", n)
	}
}

// TestR545F4AThreadNullSilent is a control: explicit null equals absent. PASS both sides.
func TestR545F4AThreadNullSilent(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"thread":null,` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := f4aDecode(t, body)
	if n := f4aThreadNote(notes); n != "" {
		t.Fatalf("thread null wrongly noted: %q", n)
	}
}

// TestR545F4AThreadAbsentSilent is a control: absent thread stays silent. PASS both sides.
func TestR545F4AThreadAbsentSilent(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"messages":[{"role":"user","content":"hi"}]}`
	_, notes := f4aDecode(t, body)
	if n := f4aThreadNote(notes); n != "" {
		t.Fatalf("absent thread wrongly noted: %q", n)
	}
}

// TestR545F4AThreadBadTypeSilent is a control: unknown type / non-object malformed
// values are not payload, no new rejection path, no note. PASS both sides.
func TestR545F4AThreadBadTypeSilent(t *testing.T) {
	for _, frag := range []string{`"thread":{"type":"bogus"},`, `"thread":"create",`, `"thread":42,`} {
		body := `{"model":"claude-sonnet-4-5","max_tokens":2048,` + frag +
			`"messages":[{"role":"user","content":"hi"}]}`
		_, notes := f4aDecode(t, body)
		if n := f4aThreadNote(notes); n != "" {
			t.Fatalf("malformed thread wrongly noted: %q", n)
		}
	}
}

// TestR545F4AThreadWireUnchanged is a control: the note-only fix never writes the
// thread config back to the wire; model/messages stay faithful. PASS both sides
// (the knob had no slot to begin with).
func TestR545F4AThreadWireUnchanged(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"thread":{"type":"create"},` +
		`"messages":[{"role":"user","content":"hi"}]}`
	req, _ := f4aDecode(t, body)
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
	if strings.Contains(string(enc), `"thread"`) {
		t.Fatalf("note-only fix must not write thread config to the wire: %s", enc)
	}
	if !strings.Contains(string(enc), `"model":"claude-sonnet-4-5"`) {
		t.Fatalf("model not preserved: %s", enc)
	}
}
