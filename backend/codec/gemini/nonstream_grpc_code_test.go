package gemini

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestNonStreamInBandGRPCCanonicalCodeMatchesStreaming(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		wantKind ir.ErrorKind
		wantHTTP int
	}{
		{"code 8 rate limit", `{"error":{"code":8,"status":"RESOURCE_EXHAUSTED","message":"Quota exceeded"}}`, ir.ErrRateLimit, 429},
		{"code 16 unauth", `{"error":{"code":16,"status":"UNAUTHENTICATED","message":"bad key"}}`, ir.ErrAuth, 401},
		{"code 7 perm denied", `{"error":{"code":7,"status":"PERMISSION_DENIED","message":"forbidden"}}`, ir.ErrAuth, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dec := newStreamDecoder()
			events, ferr := dec.Feed("", tc.body)
			if ferr != nil || len(events) == 0 || events[0].Err == nil {
				t.Fatalf("stream Feed expected error event: ferr=%v evs=%+v", ferr, events)
			}
			serr := events[0].Err

			resp, _, nerr := DecodeResponseLossy([]byte(tc.body))
			if nerr == nil || resp != nil {
				t.Fatalf("nonstream expected error and nil resp, got resp=%v err=%v", resp, nerr)
			}
			ie, ok := nerr.(*ir.Error)
			if !ok {
				t.Fatalf("error type %T want *ir.Error", nerr)
			}
			if ie.Kind != serr.Kind || ie.Retryable != serr.Retryable || ie.Message != serr.Message {
				t.Errorf("stream vs nonstream mismatch: stream=(%s,%v,%q) nonstream=(%s,%v,%q)",
					serr.Kind, serr.Retryable, serr.Message, ie.Kind, ie.Retryable, ie.Message)
			}
			if ie.Kind != tc.wantKind {
				t.Errorf("Kind=%s want %s", ie.Kind, tc.wantKind)
			}
			if ie.StatusCode >= 1 && ie.StatusCode <= 16 {
				t.Errorf("bare gRPC code leaked as HTTP StatusCode: %d", ie.StatusCode)
			}
			hs, rb := RenderError(ie)
			if tc.wantHTTP != 0 && hs != tc.wantHTTP {
				t.Errorf("RenderError HTTP=%d body=%s, want %d", hs, rb, tc.wantHTTP)
			}
			if hs < 400 || hs > 599 {
				t.Errorf("RenderError HTTP=%d out of 4xx-5xx", hs)
			}
			if tc.wantHTTP == 0 {
				var m map[string]any
				json.Unmarshal(rb, &m)
				if st, _ := m["error"].(map[string]any)["status"].(string); st == "INVALID_ARGUMENT" {
					t.Errorf("PERMISSION_DENIED rendered as INVALID_ARGUMENT: %s", rb)
				}
			}
		})
	}
}

func TestNonStreamInBandHTTPCodesStillWork(t *testing.T) {
	for _, body := range []string{
		`{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"slow down"}}`,
		`{"error":{"code":"429","status":"RESOURCE_EXHAUSTED","message":"slow down"}}`,
		`{"error":{"code":"rate_limit_exceeded","status":"RESOURCE_EXHAUSTED","message":"slow down"}}`,
	} {
		_, _, err := DecodeResponseLossy([]byte(body))
		ie, ok := err.(*ir.Error)
		if !ok || ie.Kind != ir.ErrRateLimit {
			t.Errorf("body %s got err=%+v, want ErrRateLimit", body, err)
			continue
		}
		if hs, _ := RenderError(ie); hs != 429 {
			t.Errorf("body %s RenderError HTTP=%d want 429 (StatusCode=%d)", body, hs, ie.StatusCode)
		}
	}
}
