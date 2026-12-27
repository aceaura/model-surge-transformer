package responses

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestResponsesStreamNumericMessageErrorSalvaged(t *testing.T) {
	d := newStreamDecoder()
	evs, err := d.Feed("error", `{"type":"error","code":"rate_limit_exceeded","message":42901,"param":null}`)
	if err != nil || len(evs) != 1 || evs[0].Type != ir.EvError || evs[0].Err == nil {
		t.Fatalf("Feed numeric message evs=%+v err=%v, want 1 EvError", evs, err)
	}
	ie := evs[0].Err
	if ie.Kind != ir.ErrRateLimit || !ie.Retryable {
		t.Errorf("got kind=%s retryable=%v, want rate_limit retryable", ie.Kind, ie.Retryable)
	}
	if !strings.Contains(ie.Message, "42901") || strings.Contains(ie.Message, "premature") {
		t.Errorf("message lost: %q", ie.Message)
	}
	if notes := strings.Join(d.Notes(), "\n"); strings.Contains(notes, "malformed stream frame") {
		t.Errorf("unexpected bad-frame note: %s", notes)
	}
}

func TestResponsesStreamNestedErrorNumericMessageSalvaged(t *testing.T) {
	d := newStreamDecoder()
	raw := `{"type":"response.failed","response":{"id":"resp_1","object":"response","status":"failed","error":{"code":"rate_limit_exceeded","message":42901}}}`
	evs, err := d.Feed("response.failed", raw)
	found := false
	for _, e := range evs {
		if e.Type == ir.EvError && e.Err != nil {
			found = true
			if e.Err.Kind != ir.ErrRateLimit {
				t.Errorf("nested error kind=%s want rate_limit", e.Err.Kind)
			}
			if !strings.Contains(e.Err.Message, "42901") {
				t.Errorf("nested error message lost: %q", e.Err.Message)
			}
		}
	}
	if err != nil || !found {
		t.Fatalf("nested response.failed numeric message dropped: evs=%+v err=%v", evs, err)
	}
}

func TestResponsesStreamTruncatedErrorStillBadFrame(t *testing.T) {
	d := newStreamDecoder()
	evs, _ := d.Feed("error", `{"type":"error","message":`)
	for _, e := range evs {
		if e.Type == ir.EvError {
			t.Fatalf("truncated frame must not emit EvError: %+v", e.Err)
		}
	}
	if notes := strings.Join(d.Notes(), "\n"); !strings.Contains(notes, "malformed stream frame") {
		t.Errorf("expected bad-frame skip note for truncated frame, got %q", notes)
	}
}
