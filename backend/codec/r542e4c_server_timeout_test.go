// Placement: backend/codec/r542e4c_server_timeout_test.go
// Package clause: package codec_test
//
// Lane C: anthropic 2.25.0 server-side working-time bound server_timeout_minutes
// (official beta message_create_params.server_timeout_minutes:246: an integer
// from 15 to 60, default 60 — how many minutes the server works on the request;
// a request still running at the timeout ends in timeout_error, or with
// resumption enabled and new output, stop_reason "server_timeout"). ir.Request
// has no server_timeout_minutes slot, wireRequest does not model the key,
// json.Unmarshal silently swallows it, the anthropic->anthropic roundtrip
// evaporates it, and no DecodeNotes report it. Fix is request-side note-only
// (ResumptionDropNote-style DecodeNotes channel): real payload (integer 15..59,
// a non-default bound) reported; 60 (explicit default) / absent / null /
// non-integer / out-of-range silent (rule a).
//
// Run: go test ./codec -run TestR542E4C -count=1 -v
// Pre-fix: TestR542E4CServerTimeout{30,15}Noted core assertions FAIL (no note at
// runtime); controls (60/null/absent/string/float/out-of-range silent, wire
// unchanged) PASS. Post-fix: all PASS.
package codec_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// e4cDecode decodes an anthropic request body, returning IR and request-side notes.
func e4cDecode(t *testing.T, body string) (*ir.Request, []string) {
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

// e4cTimeoutNote finds the working-time bound drop note.
func e4cTimeoutNote(notes []string) string {
	for _, n := range notes {
		if strings.Contains(n, "server_timeout_minutes") && strings.Contains(n, "working-time bound") {
			return n
		}
	}
	return ""
}

// TestR542E4CServerTimeout30Noted is a core failing assertion:
// server_timeout_minutes=30 (non-default bound) must emit one drop note.
// Pre-fix: zero notes, FAIL.
func TestR542E4CServerTimeout30Noted(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"server_timeout_minutes":30,` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := e4cDecode(t, body)
	if e4cTimeoutNote(notes) == "" {
		t.Fatalf("server_timeout_minutes=30 present but no working-time bound drop note; notes=%v", notes)
	}
}

// TestR542E4CServerTimeout15Noted is a core failing assertion: the lower bound
// server_timeout_minutes=15 must also emit the note. Pre-fix FAIL.
func TestR542E4CServerTimeout15Noted(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"server_timeout_minutes":15,` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := e4cDecode(t, body)
	if e4cTimeoutNote(notes) == "" {
		t.Fatalf("server_timeout_minutes=15 present but no note; notes=%v", notes)
	}
}

// TestR542E4CServerTimeout60Silent is a control: 60 is the explicit default,
// semantically equal to absent, and must stay silent (rule a). PASS both sides.
func TestR542E4CServerTimeout60Silent(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"server_timeout_minutes":60,` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := e4cDecode(t, body)
	if n := e4cTimeoutNote(notes); n != "" {
		t.Fatalf("server_timeout_minutes=60 (default) wrongly noted: %q", n)
	}
}

// TestR542E4CServerTimeoutNullSilent is a control: explicit null equals absent.
// PASS both sides.
func TestR542E4CServerTimeoutNullSilent(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"server_timeout_minutes":null,` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := e4cDecode(t, body)
	if n := e4cTimeoutNote(notes); n != "" {
		t.Fatalf("server_timeout_minutes null wrongly noted: %q", n)
	}
}

// TestR542E4CServerTimeoutAbsentSilent is a control: absent bound stays silent.
// PASS both sides.
func TestR542E4CServerTimeoutAbsentSilent(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"messages":[{"role":"user","content":"hi"}]}`
	_, notes := e4cDecode(t, body)
	if n := e4cTimeoutNote(notes); n != "" {
		t.Fatalf("absent server_timeout_minutes wrongly noted: %q", n)
	}
}

// TestR542E4CServerTimeoutNonIntegerSilent is a control: string / float values
// are not the official integer shape, not payload, no new rejection path, no
// note (rule a). PASS both sides.
func TestR542E4CServerTimeoutNonIntegerSilent(t *testing.T) {
	for _, frag := range []string{`"server_timeout_minutes":"30",`, `"server_timeout_minutes":30.5,`, `"server_timeout_minutes":true,`} {
		body := `{"model":"claude-sonnet-4-5","max_tokens":2048,` + frag +
			`"messages":[{"role":"user","content":"hi"}]}`
		_, notes := e4cDecode(t, body)
		if n := e4cTimeoutNote(notes); n != "" {
			t.Fatalf("non-integer server_timeout_minutes wrongly noted: %q", n)
		}
	}
}

// TestR542E4CServerTimeoutOutOfRangeSilent is a control: integers outside the
// official 15..60 range are malformed, not payload, no note (rule a).
// PASS both sides.
func TestR542E4CServerTimeoutOutOfRangeSilent(t *testing.T) {
	for _, frag := range []string{`"server_timeout_minutes":10,`, `"server_timeout_minutes":61,`, `"server_timeout_minutes":0,`, `"server_timeout_minutes":-5,`} {
		body := `{"model":"claude-sonnet-4-5","max_tokens":2048,` + frag +
			`"messages":[{"role":"user","content":"hi"}]}`
		_, notes := e4cDecode(t, body)
		if n := e4cTimeoutNote(notes); n != "" {
			t.Fatalf("out-of-range server_timeout_minutes wrongly noted: %q", n)
		}
	}
}

// TestR542E4CServerTimeoutWireUnchanged is a control: the note-only fix never
// writes server_timeout_minutes back to the wire; model/messages stay faithful.
// PASS both sides.
func TestR542E4CServerTimeoutWireUnchanged(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"server_timeout_minutes":30,` +
		`"messages":[{"role":"user","content":"hi"}]}`
	req, _ := e4cDecode(t, body)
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
	if strings.Contains(string(enc), `"server_timeout_minutes"`) {
		t.Fatalf("note-only fix must not write server_timeout_minutes to the wire: %s", enc)
	}
	if !strings.Contains(string(enc), `"model":"claude-sonnet-4-5"`) {
		t.Fatalf("model not preserved: %s", enc)
	}
}
