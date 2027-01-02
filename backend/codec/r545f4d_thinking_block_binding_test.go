// Placement: backend/codec/r545f4d_thinking_block_binding_test.go
// Package clause: package codec_test
//
// Lane D: anthropic 2.25.0 beta thinking sub-field block_binding (official
// beta_thinking_config_enabled_param.py:27 / beta_thinking_config_adaptive_param.py:14,
// BetaThinkingBlockBindingParam: {"prefix_mismatch_behavior":"error"|"drop_block"},
// with anthropic-beta: thinking-binding-controls-2026-08-01). It controls what
// happens when a thinking block sent back in messages fails the conversation check
// (created in a different conversation, or preceding messages changed): error (the
// default) fails the request with 400; drop_block removes the failing blocks so the
// request proceeds (each removal reported in input_transformations). ir.ThinkingConfig
// has no block_binding slot, the anthropic->anthropic roundtrip evaporates the
// sub-field, and no DecodeNotes report it.
//
// RED LINE: the thinking BODY (enabled/disabled/adaptive + budget) is already IR
// modeled and the outbound shaping is LOCKED — budget clamp (shape.go shapeParams:
// budget_tokens >= max_tokens -> max_tokens-1) and adaptive->enabled fold
// (anthropic_thinking.go shapeAnthropicThinkingModelCaps on non-adaptive models).
// This fix is note-only: it scans body.thinking.block_binding raw text and never
// touches IR ThinkingConfig modeling or the locked shaping. The control tests below
// prove the shaping still happens (clamp + fold) and the forwarded thinking body is
// unchanged, alongside the drop_block note and error/empty-object silence.
//
// Run: go test ./codec -run TestR545F4D -count=1 -v
// Pre-fix: TestR545F4DBinding{DropBlock,AdaptiveDropBlock}Noted core assertions FAIL;
// controls (error/empty/null/absent silent, shaping preserved, wire unchanged) PASS.
// Post-fix: all PASS.
package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// f4dDecode decodes an anthropic request body, returning IR and request-side notes.
func f4dDecode(t *testing.T, body string) (*ir.Request, []string) {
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

// f4dEncode re-encodes the decoded IR for the same anthropic family (round-trip).
func f4dEncode(t *testing.T, req *ir.Request) []byte {
	t.Helper()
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
	return enc
}

// f4dBindingNote finds the thinking block-binding drop note.
func f4dBindingNote(notes []string) string {
	for _, n := range notes {
		if strings.Contains(n, "block-binding control") && strings.Contains(n, "block_binding") {
			return n
		}
	}
	return ""
}

// f4dRoundtripThinking extracts the thinking object from a forwarded body.
func f4dRoundtripThinking(t *testing.T, enc []byte) (typ string, budget int, binding json.RawMessage) {
	t.Helper()
	var rt struct {
		Thinking struct {
			Type         string          `json:"type"`
			BudgetTokens int             `json:"budget_tokens"`
			BlockBinding json.RawMessage `json:"block_binding"`
		} `json:"thinking"`
	}
	if err := json.Unmarshal(enc, &rt); err != nil {
		t.Fatalf("roundtrip thinking parse: %v", err)
	}
	return rt.Thinking.Type, rt.Thinking.BudgetTokens, rt.Thinking.BlockBinding
}

// TestR545F4DBindingDropBlockNoted is a core failing assertion: enabled thinking
// with block_binding {"prefix_mismatch_behavior":"drop_block"} must emit one
// block-binding drop note. Pre-fix: zero notes, FAIL.
func TestR545F4DBindingDropBlockNoted(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,` +
		`"thinking":{"type":"enabled","budget_tokens":1024,"block_binding":{"prefix_mismatch_behavior":"drop_block"}},` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := f4dDecode(t, body)
	if f4dBindingNote(notes) == "" {
		t.Fatalf("thinking block_binding drop_block present but no drop note; notes=%v", notes)
	}
}

// TestR545F4DBindingAdaptiveDropBlockNoted is a core failing assertion: adaptive
// thinking with drop_block must also emit the note. Pre-fix: FAIL.
func TestR545F4DBindingAdaptiveDropBlockNoted(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,` +
		`"thinking":{"type":"adaptive","block_binding":{"prefix_mismatch_behavior":"drop_block"}},` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := f4dDecode(t, body)
	if f4dBindingNote(notes) == "" {
		t.Fatalf("adaptive thinking block_binding drop_block present but no drop note; notes=%v", notes)
	}
}

// TestR545F4DBindingErrorSilent is a control: prefix_mismatch_behavior=error is the
// explicit default, semantically equal to absent (rule a default-equivalent silence).
// PASS both sides.
func TestR545F4DBindingErrorSilent(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,` +
		`"thinking":{"type":"enabled","budget_tokens":1024,"block_binding":{"prefix_mismatch_behavior":"error"}},` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := f4dDecode(t, body)
	if n := f4dBindingNote(notes); n != "" {
		t.Fatalf("block_binding error (default) wrongly noted: %q", n)
	}
}

// TestR545F4DBindingEmptyObjectSilent is a control: an empty block_binding object {}
// means every default (official "an empty object means every default") and must stay
// silent (rule a). PASS both sides.
func TestR545F4DBindingEmptyObjectSilent(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,` +
		`"thinking":{"type":"enabled","budget_tokens":1024,"block_binding":{}},` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := f4dDecode(t, body)
	if n := f4dBindingNote(notes); n != "" {
		t.Fatalf("block_binding empty object wrongly noted: %q", n)
	}
}

// TestR545F4DBindingNullSilent is a control: explicit null block_binding equals
// absent. PASS both sides.
func TestR545F4DBindingNullSilent(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,` +
		`"thinking":{"type":"enabled","budget_tokens":1024,"block_binding":null},` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := f4dDecode(t, body)
	if n := f4dBindingNote(notes); n != "" {
		t.Fatalf("block_binding null wrongly noted: %q", n)
	}
}

// TestR545F4DBindingAbsentSilent is a control: thinking without block_binding stays
// silent. PASS both sides.
func TestR545F4DBindingAbsentSilent(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,` +
		`"thinking":{"type":"enabled","budget_tokens":1024},` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := f4dDecode(t, body)
	if n := f4dBindingNote(notes); n != "" {
		t.Fatalf("absent block_binding wrongly noted: %q", n)
	}
}

// TestR545F4DBindingThinkingShapingPreserved is the lane-D red-line control: the
// locked outbound thinking shaping must still happen with drop_block present, and
// block_binding must never be written to the wire. PASS both sides (the note-only
// fix does not touch IR ThinkingConfig modeling or the shaping).
//   - budget clamp: enabled budget_tokens 2048 with max_tokens 2048 -> 2047.
//   - adaptive fold: adaptive on claude-sonnet-4-5 (non-adaptive model) -> enabled
//     with budget_tokens 1024.
func TestR545F4DBindingThinkingShapingPreserved(t *testing.T) {
	clampBody := `{"model":"claude-sonnet-4-5","max_tokens":2048,` +
		`"thinking":{"type":"enabled","budget_tokens":2048,"block_binding":{"prefix_mismatch_behavior":"drop_block"}},` +
		`"messages":[{"role":"user","content":"hi"}]}`
	req, _ := f4dDecode(t, clampBody)
	typ, budget, binding := f4dRoundtripThinking(t, f4dEncode(t, req))
	if typ != "enabled" || budget != 2047 {
		t.Fatalf("budget clamp shaping changed: want enabled/2047, got %s/%d", typ, budget)
	}
	if len(binding) != 0 {
		t.Fatalf("note-only fix must not write block_binding to the wire: %s", binding)
	}

	foldBody := `{"model":"claude-sonnet-4-5","max_tokens":2048,` +
		`"thinking":{"type":"adaptive","block_binding":{"prefix_mismatch_behavior":"drop_block"}},` +
		`"messages":[{"role":"user","content":"hi"}]}`
	req2, _ := f4dDecode(t, foldBody)
	typ2, budget2, binding2 := f4dRoundtripThinking(t, f4dEncode(t, req2))
	if typ2 != "enabled" || budget2 != 1024 {
		t.Fatalf("adaptive fold shaping changed: want enabled/1024, got %s/%d", typ2, budget2)
	}
	if len(binding2) != 0 {
		t.Fatalf("note-only fix must not write block_binding to the wire: %s", binding2)
	}
}

// TestR545F4DBindingWireUnchanged is a control: the note-only fix never writes
// block_binding back to the wire and the thinking body stays faithfully shaped
// (enabled + budget preserved below the clamp threshold). PASS both sides.
func TestR545F4DBindingWireUnchanged(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,` +
		`"thinking":{"type":"enabled","budget_tokens":1024,"block_binding":{"prefix_mismatch_behavior":"drop_block"}},` +
		`"messages":[{"role":"user","content":"hi"}]}`
	req, _ := f4dDecode(t, body)
	enc := f4dEncode(t, req)
	if strings.Contains(string(enc), `"block_binding"`) {
		t.Fatalf("note-only fix must not write block_binding to the wire: %s", enc)
	}
	typ, budget, _ := f4dRoundtripThinking(t, enc)
	if typ != "enabled" || budget != 1024 {
		t.Fatalf("thinking body not preserved: want enabled/1024, got %s/%d", typ, budget)
	}
	if !strings.Contains(string(enc), `"model":"claude-sonnet-4-5"`) {
		t.Fatalf("model not preserved: %s", enc)
	}
}
