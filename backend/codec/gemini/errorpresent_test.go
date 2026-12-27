package gemini

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestGeminiNonStreamEmptyErrorObjectDoesNotOverrideCandidates(t *testing.T) {
	for _, prefix := range []string{`"error":{},`, `"error":null,`, ``} {
		body := []byte(`{` + prefix + `"candidates":[{"index":0,"content":{"parts":[{"text":"hello"}]},"finishReason":"STOP"}]}`)
		resp, err := DecodeResponse(body)
		if err != nil || resp == nil {
			t.Errorf("DecodeResponse err=%v resp=%v for %s", err, resp, body)
		} else {
			found := false
			for _, b := range resp.Content {
				if b.Text == "hello" {
					found = true
				}
			}
			if !found {
				t.Errorf("text hello missing: %+v", resp.Content)
			}
		}
		r2, _, err2 := DecodeResponseLossy(body)
		if err2 != nil || r2 == nil {
			t.Errorf("DecodeResponseLossy err=%v for %s", err2, body)
		}
	}
}

func TestGeminiStreamEmptyErrorObjectDoesNotKillStream(t *testing.T) {
	dec := newStreamDecoder()
	evs1, ferr := dec.Feed("", `{"error":{}}`)
	if ferr != nil {
		t.Fatalf("Feed error frame 1: %v", ferr)
	}
	for _, ev := range evs1 {
		if ev.Type == ir.EvError {
			t.Fatalf("empty error object emitted EvError: %+v", ev.Err)
		}
	}
	evs2, ferr := dec.Feed("", `{"candidates":[{"index":0,"content":{"parts":[{"text":"hi"}]},"finishReason":"STOP"}]}`)
	if ferr != nil {
		t.Fatalf("Feed text chunk: %v", ferr)
	}
	gotText := false
	for _, ev := range append(append([]ir.Event{}, evs1...), evs2...) {
		if ev.Type == ir.EvError {
			t.Errorf("unexpected EvError: %+v", ev.Err)
		}
		if ev.Type == ir.EvTextDelta && strings.Contains(ev.Text, "hi") {
			gotText = true
		}
	}
	if !gotText {
		t.Errorf("text 'hi' not emitted after empty error frame: %+v", evs2)
	}
}

func TestGeminiConvertErrorNeverEmitsEmptyMessage(t *testing.T) {
	for _, raw := range []string{
		`{"error":{"code":429}}`,
		`{"error":{"code":8,"status":"RESOURCE_EXHAUSTED"}}`,
		`{"error":{"code":503}}`,
	} {
		_, _, err := DecodeResponseLossy([]byte(raw))
		ie, ok := err.(*ir.Error)
		if !ok || ie.Message == "" {
			t.Errorf("expected non-empty *ir.Error message for %s, got %#v", raw, err)
			continue
		}
		hs, body := RenderError(ie)
		if hs < 400 || hs > 599 {
			t.Errorf("HTTP %d for %s", hs, raw)
		}
		var m map[string]any
		json.Unmarshal(body, &m)
		if m["error"].(map[string]any)["message"] == "" {
			t.Errorf("rendered empty message: %s", body)
		}
	}
}
