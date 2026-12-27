package gemini

import (
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestGeminiStreamNumericMessageErrorSalvagedWithRetryInfo(t *testing.T) {
	d := newStreamDecoder()
	raw := `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":42901,"details":[{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"30s"}]}}`
	evs, err := d.Feed("", raw)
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
	due := time.Until(ie.RetryAfter)
	if due < 25*time.Second || due > 35*time.Second {
		t.Errorf("RetryAfter=%v (in %v), want ~30s", ie.RetryAfter, due)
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

func TestGeminiStreamTruncatedErrorStillBadFrame(t *testing.T) {
	d := newStreamDecoder()
	evs, _ := d.Feed("", `{"error":`)
	for _, e := range evs {
		if e.Type == ir.EvError {
			t.Fatalf("truncated frame must not emit EvError: %+v", e.Err)
		}
	}
	if notes := strings.Join(d.Notes(), "\n"); !strings.Contains(notes, "malformed stream frame") {
		t.Errorf("expected bad-frame skip note for truncated frame, got %q", notes)
	}
}
