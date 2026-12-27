package anthropic

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestAnthropicStreamNumericMessageErrorSalvaged(t *testing.T) {
	d := newStreamDecoder()
	evs, err := d.Feed("error", `{"type":"error","error":{"type":"rate_limit_error","message":429}}`)
	if err != nil || len(evs) != 1 || evs[0].Type != ir.EvError || evs[0].Err == nil {
		t.Fatalf("Feed numeric message evs=%+v err=%v, want 1 EvError", evs, err)
	}
	ie := evs[0].Err
	if ie.Kind != ir.ErrRateLimit || !ie.Retryable {
		t.Errorf("got kind=%s retryable=%v, want rate_limit retryable", ie.Kind, ie.Retryable)
	}
	if strings.Contains(ie.Message, "premature") || strings.Contains(ie.Code, "stream_premature_eof") {
		t.Errorf("got premature EOF instead of rate limit: %+v", ie)
	}
	if d.TerminalInfo().State != ir.TerminalFailed {
		t.Errorf("TerminalInfo state=%s want failed", d.TerminalInfo().State)
	}
	fin := d.Finish()
	for _, e := range fin {
		if e.Type == ir.EvError {
			t.Errorf("Finish emitted extra EvError: %+v", e.Err)
		}
	}
	if notes := strings.Join(d.Notes(), "\n"); strings.Contains(notes, "malformed stream frame") {
		t.Errorf("unexpected bad-frame note: %s", notes)
	}
}

func TestAnthropicStreamStringErrorFieldSalvaged(t *testing.T) {
	d := newStreamDecoder()
	evs, err := d.Feed("error", `{"type":"error","error":"rate limit exceeded, slow down"}`)
	if err != nil || len(evs) != 1 || evs[0].Err == nil {
		t.Fatalf("Feed string error evs=%+v err=%v, want 1 EvError", evs, err)
	}
	if !strings.Contains(evs[0].Err.Message, "rate limit exceeded, slow down") {
		t.Errorf("string error message lost: %q", evs[0].Err.Message)
	}
	if strings.Contains(evs[0].Err.Code, "stream_premature_eof") {
		t.Errorf("got premature EOF code: %+v", evs[0].Err)
	}
}

func TestAnthropicStreamTruncatedErrorStillBadFrame(t *testing.T) {
	d := newStreamDecoder()
	evs, _ := d.Feed("error", `{"type":"error","error":`)
	for _, e := range evs {
		if e.Type == ir.EvError {
			t.Fatalf("truncated frame must not emit EvError: %+v", e.Err)
		}
	}
	if notes := strings.Join(d.Notes(), "\n"); !strings.Contains(notes, "malformed stream frame") {
		t.Errorf("expected bad-frame skip note for truncated frame, got %q", notes)
	}
}
