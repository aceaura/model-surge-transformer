// Placement: backend/codec/r542e4a_compaction_config_test.go
// Package clause: package codec_test
//
// Lane A: anthropic 2.25.0 beta top-level compaction configuration
// (official beta message_create_params.compaction:158, BetaCompactionConfigParam:
// {"type":"summarize"} turns the request into a compaction request; optional
// instructions replaces the server summarization prompt, empty/whitespace counts
// as absent). Setting it makes the upstream summarize the conversation into a
// single signed compaction block (stop_reason "compaction") instead of sampling
// an ordinary reply. Distinct from the compaction BLOCK (BlockOpaque verbatim
// preservation) and compaction_delta (stream receipt note): this is the top-level
// request config knob. ir.Request has no compaction-config slot, wireRequest does
// not model the key, json.Unmarshal silently swallows it, the anthropic->anthropic
// roundtrip evaporates it, and no DecodeNotes report it. Fix is request-side
// note-only (ResumptionDropNote-style DecodeNotes channel): real payload
// (type==summarize, with/without instructions) reported; empty shell / absent /
// null / unknown type silent (rule a).
//
// Run: go test ./codec -run TestR542E4A -count=1 -v
// Pre-fix: TestR542E4ACompaction{Summarize,Instructions}Noted core assertions FAIL
// (no note at runtime); controls (empty/null/absent/bad-type silent, compaction
// block preserved, wire unchanged) PASS. Post-fix: all PASS.
package codec_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// e4aDecode decodes an anthropic request body, returning IR and request-side notes.
func e4aDecode(t *testing.T, body string) (*ir.Request, []string) {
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

// e4aCompactionNote finds the compaction-config drop note.
func e4aCompactionNote(notes []string) string {
	for _, n := range notes {
		if strings.Contains(n, "compaction configuration") && strings.Contains(n, "compaction") {
			return n
		}
	}
	return ""
}

// TestR542E4ACompactionSummarizeNoted is a core failing assertion:
// compaction {"type":"summarize"} must emit one compaction-config drop note.
// Pre-fix: zero notes, FAIL.
func TestR542E4ACompactionSummarizeNoted(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"compaction":{"type":"summarize"},` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := e4aDecode(t, body)
	if e4aCompactionNote(notes) == "" {
		t.Fatalf("compaction summarize present but no compaction-config drop note; notes=%v", notes)
	}
}

// TestR542E4ACompactionInstructionsNoted is a core failing assertion:
// compaction with custom summarization instructions must also emit the note.
// Pre-fix: FAIL.
func TestR542E4ACompactionInstructionsNoted(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,` +
		`"compaction":{"type":"summarize","instructions":"Summarize the conversation so far."},` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := e4aDecode(t, body)
	if e4aCompactionNote(notes) == "" {
		t.Fatalf("compaction summarize+instructions present but no note; notes=%v", notes)
	}
}

// TestR542E4ACompactionEmptyShellSilent is a control: the empty object shell {}
// carries no compaction declaration and must stay silent (rule a). PASS both sides.
func TestR542E4ACompactionEmptyShellSilent(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"compaction":{},` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := e4aDecode(t, body)
	if n := e4aCompactionNote(notes); n != "" {
		t.Fatalf("compaction empty shell wrongly noted: %q", n)
	}
}

// TestR542E4ACompactionNullSilent is a control: explicit null equals absent.
// PASS both sides.
func TestR542E4ACompactionNullSilent(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"compaction":null,` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := e4aDecode(t, body)
	if n := e4aCompactionNote(notes); n != "" {
		t.Fatalf("compaction null wrongly noted: %q", n)
	}
}

// TestR542E4ACompactionAbsentSilent is a control: absent compaction stays silent.
// PASS both sides.
func TestR542E4ACompactionAbsentSilent(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"messages":[{"role":"user","content":"hi"}]}`
	_, notes := e4aDecode(t, body)
	if n := e4aCompactionNote(notes); n != "" {
		t.Fatalf("absent compaction wrongly noted: %q", n)
	}
}

// TestR542E4ACompactionBadTypeSilent is a control: unknown type / non-object
// malformed values are not payload, no new rejection path, no note. PASS both sides.
func TestR542E4ACompactionBadTypeSilent(t *testing.T) {
	for _, frag := range []string{`"compaction":{"type":"bogus"},`, `"compaction":"summarize",`, `"compaction":42,`} {
		body := `{"model":"claude-sonnet-4-5","max_tokens":2048,` + frag +
			`"messages":[{"role":"user","content":"hi"}]}`
		_, notes := e4aDecode(t, body)
		if n := e4aCompactionNote(notes); n != "" {
			t.Fatalf("malformed compaction wrongly noted: %q", n)
		}
	}
}

// TestR542E4ACompactionBlockPreserved is a control: a compaction BLOCK in message
// history stays BlockOpaque verbatim (locked territory) while the top-level config
// note is emitted; the fix must not disturb the block path. Block assertions PASS
// both sides; the note assertion FAILs pre-fix / PASSes post-fix (core兼control).
func TestR542E4ACompactionBlockPreserved(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"compaction":{"type":"summarize"},` +
		`"messages":[{"role":"user","content":[{"type":"compaction","content":"summary","signature":"sig","tool_changes":[]}]},` +
		`{"role":"user","content":"hi"}]}`
	req, notes := e4aDecode(t, body)
	if len(req.Messages) == 0 || len(req.Messages[0].Content) == 0 {
		t.Fatalf("messages/content missing: %+v", req.Messages)
	}
	blk := req.Messages[0].Content[0]
	if blk.Type != ir.BlockOpaque || blk.Opaque == nil || blk.Opaque.WireType != "compaction" {
		t.Fatalf("compaction block not preserved as BlockOpaque: %+v", blk)
	}
	if !strings.Contains(string(blk.Opaque.Body), `"signature":"sig"`) {
		t.Fatalf("compaction block body not verbatim: %s", blk.Opaque.Body)
	}
	if e4aCompactionNote(notes) == "" {
		t.Fatalf("compaction config (alongside preserved block) not noted; notes=%v", notes)
	}
}

// TestR542E4ACompactionWireUnchanged is a control: the note-only fix never writes
// the compaction config back to the wire; model/messages stay faithful. PASS both
// sides (the knob had no slot to begin with).
func TestR542E4ACompactionWireUnchanged(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"compaction":{"type":"summarize"},` +
		`"messages":[{"role":"user","content":"hi"}]}`
	req, _ := e4aDecode(t, body)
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
	if strings.Contains(string(enc), `"compaction"`) {
		t.Fatalf("note-only fix must not write compaction config to the wire: %s", enc)
	}
	if !strings.Contains(string(enc), `"model":"claude-sonnet-4-5"`) {
		t.Fatalf("model not preserved: %s", enc)
	}
}
