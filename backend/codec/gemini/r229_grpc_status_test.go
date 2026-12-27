package gemini_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r229GemOutbound(t *testing.T) codec.OutboundCodec {
	t.Helper()
	oc, ok := codec.Outbound("gemini")
	if !ok {
		t.Fatalf("gemini outbound not registered")
	}
	return oc
}

func r229GemInbound(t *testing.T) codec.InboundCodec {
	t.Helper()
	ic, ok := codec.Inbound("gemini")
	if !ok {
		t.Fatalf("gemini inbound not registered")
	}
	return ic
}

// Positive control 1: standard Google REST error envelope with HTTP status and status string.
func TestR229GeminiControlStandardRESTError(t *testing.T) {
	oc := r229GemOutbound(t)
	e := oc.DecodeError(429, nil, []byte(`{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"Quota exceeded"}}`))
	if e == nil || e.Kind != ir.ErrRateLimit || e.StatusCode != 429 {
		t.Errorf("control rate limit: got %+v", e)
	}
	e2 := oc.DecodeError(401, nil, []byte(`{"error":{"code":401,"status":"UNAUTHENTICATED","message":"bad key"}}`))
	if e2 == nil || e2.Kind != ir.ErrAuth || e2.StatusCode != 401 {
		t.Errorf("control auth: got %+v", e2)
	}
	hs, _ := r229GemInbound(t).RenderError(e)
	if hs != 429 {
		t.Errorf("control RenderError status = %d, want 429", hs)
	}
}

// Positive control 2: RetryInfo detail and error.param on standard body still decode.
func TestR229GeminiControlRetryInfoAndErrorParam(t *testing.T) {
	oc := r229GemOutbound(t)
	body := []byte(`{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"Quota exceeded","param":"max_tokens","details":[{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"30s"}]}}`)
	e := oc.DecodeError(429, nil, body)
	if e.Kind != ir.ErrRateLimit || e.RetryAfter.IsZero() {
		t.Errorf("control RetryInfo: kind=%s retryAfter=%v", e.Kind, e.RetryAfter)
	}
	if e.Param != "max_tokens" {
		t.Errorf("control error.param = %q, want max_tokens", e.Param)
	}
}

// Positive control 3: explicit non-zero HTTP status with non-numeric status string parity.
func TestR229GeminiControlContextOverflowHTTPStatus(t *testing.T) {
	oc := r229GemOutbound(t)
	body := []byte(`{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"input token count exceeds the maximum allowed"}}`)
	e := oc.DecodeError(400, nil, body)
	if e.Kind != ir.ErrContextExceeded {
		t.Errorf("control context overflow kind = %s, want %s", e.Kind, ir.ErrContextExceeded)
	}
}

var waveVCanonicalCases = []struct {
	name     string
	code     int
	wantKind ir.ErrorKind
	wantHTTP int
}{
	{"CANCELLED 1", 1, ir.ErrCanceled, 499},
	{"INVALID_ARGUMENT 3", 3, ir.ErrInvalidRequest, 400},
	{"DEADLINE_EXCEEDED 4", 4, ir.ErrTimeout, 504},
	{"NOT_FOUND 5", 5, ir.ErrNotFound, 404},
	{"PERMISSION_DENIED 7", 7, ir.ErrAuth, 403},
	{"RESOURCE_EXHAUSTED 8", 8, ir.ErrRateLimit, 429},
	{"UNAVAILABLE 14", 14, ir.ErrUpstream, 503},
	{"UNAUTHENTICATED 16", 16, ir.ErrAuth, 401},
}

func waveVGRPCBody(code int, status string) string {
	if status != "" {
		return fmt.Sprintf(`{"error":{"code":%d,"status":%q,"message":"rpc failed"}}`, code, status)
	}
	return fmt.Sprintf(`{"error":{"code":%d,"message":"rpc failed"}}`, code)
}

// Target 1: bare google.rpc.Status numeric canonical code (status string omitted) via HTTP DecodeError.
func TestR229GeminiBareGRPCCodeDecodeError(t *testing.T) {
	oc := r229GemOutbound(t)
	for _, tc := range waveVCanonicalCases {
		t.Run(tc.name, func(t *testing.T) {
			body := waveVGRPCBody(tc.code, "")
			for _, httpStatus := range []int{0, 200} {
				e := oc.DecodeError(httpStatus, nil, []byte(body))
				if e == nil {
					t.Fatalf("nil error")
				}
				if e.Kind != tc.wantKind {
					t.Errorf("DecodeError(%d, %s) Kind = %s, want %s", httpStatus, body, e.Kind, tc.wantKind)
				}
				if e.StatusCode != tc.wantHTTP {
					t.Errorf("DecodeError(%d, %s) StatusCode = %d, want %d (bare gRPC %d must not leak)", httpStatus, body, e.StatusCode, tc.wantHTTP, tc.code)
				}
				if e.StatusCode >= 1 && e.StatusCode <= 16 {
					t.Errorf("bare gRPC code leaked as HTTP StatusCode: %d", e.StatusCode)
				}
			}
		})
	}
}

// Target 2: in-band HTTP 200 with code:8 and status string must not report StatusCode 200.
func TestR229GeminiInBandStatusCodeNot200(t *testing.T) {
	oc := r229GemOutbound(t)
	e := oc.DecodeError(200, nil, []byte(`{"error":{"code":8,"status":"RESOURCE_EXHAUSTED","message":"Quota exceeded"}}`))
	if e.Kind != ir.ErrRateLimit {
		t.Errorf("Kind = %s, want rate_limit", e.Kind)
	}
	if e.StatusCode != 429 {
		t.Errorf("StatusCode = %d, want 429 (200 is not an error status)", e.StatusCode)
	}
}

// Target 3: same bare numeric codes arriving in SSE stream error frames and non-stream in-band bodies.
func TestR229GeminiBareGRPCCodeStreamAndInBand(t *testing.T) {
	oc := r229GemOutbound(t)
	for _, tc := range waveVCanonicalCases {
		t.Run(tc.name, func(t *testing.T) {
			body := waveVGRPCBody(tc.code, "")
			dec := oc.NewStreamDecoder()
			evs, ferr := dec.Feed("", body)
			if ferr != nil {
				t.Fatalf("stream Feed error: %v", ferr)
			}
			if len(evs) == 0 || evs[0].Err == nil {
				t.Fatalf("stream produced no error event: %+v", evs)
			}
			if evs[0].Err.Kind != tc.wantKind {
				t.Errorf("stream error Kind = %s, want %s", evs[0].Err.Kind, tc.wantKind)
			}
			if evs[0].Err.StatusCode != tc.wantHTTP {
				t.Errorf("stream error StatusCode = %d, want %d", evs[0].Err.StatusCode, tc.wantHTTP)
			}
			// Rendered gateway frame to a Gemini client must then be an HTTP-shaped error the SDK accepts.
			frames := r229GemInbound(t).RenderStreamError(evs[0].Err)
			parts := make([]string, 0, len(frames))
			for _, fr := range frames {
				parts = append(parts, string(fr))
			}
			joined := strings.Join(parts, "\n")
			if !strings.HasPrefix(joined, "data:") {
				t.Errorf("expected SSE data frame, got %q", joined)
			}
			var wire struct {
				Error struct {
					Code int `json:"code"`
				} `json:"error"`
			}
			_ = json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(frames[0])), "data:"))), &wire)
			if wire.Error.Code < 400 || wire.Error.Code > 599 {
				t.Errorf("rendered stream error numeric code %d outside HTTP range", wire.Error.Code)
			}

			lrd, ok := oc.(codec.LossyResponseDecoder)
			if !ok {
				t.Fatalf("gemini outbound lacks LossyResponseDecoder")
			}
			_, _, derr := lrd.DecodeResponseLossy([]byte(body))
			ie, ok := derr.(*ir.Error)
			if !ok || ie == nil {
				t.Fatalf("non-stream in-band expected *ir.Error, got %T (%v)", derr, derr)
			}
			if ie.Kind != tc.wantKind {
				t.Errorf("non-stream in-band Kind = %s, want %s", ie.Kind, tc.wantKind)
			}
		})
	}
}

// Target 4: google.rpc.BadRequest.fieldViolations[].field survives decode and RenderError->DecodeError roundtrip.
func TestR229GeminiFieldViolationsParam(t *testing.T) {
	oc := r229GemOutbound(t)
	raw := `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"Invalid value at 'generation_config.temperature'","details":[{"@type":"type.googleapis.com/google.rpc.BadRequest","fieldViolations":[{"field":"generation_config.temperature","description":"must be in [0,2]"}]}]}}`
	e := oc.DecodeError(400, nil, []byte(raw))
	if e.Param != "generation_config.temperature" {
		t.Errorf("DecodeError Param from BadRequest.fieldViolations = %q, want generation_config.temperature", e.Param)
	}

	orig := ir.NewError(ir.ErrInvalidRequest, 400, "INVALID_ARGUMENT", "temperature out of range")
	orig.Param = "generation_config.temperature"
	hs, rendered := r229GemInbound(t).RenderError(orig)
	back := oc.DecodeError(hs, nil, rendered)
	if back.Param != orig.Param {
		t.Errorf("RenderError->DecodeError lost Param: got %q, want %q (rendered %s)", back.Param, orig.Param, rendered)
	}

	// Stream frame carrying fieldViolations also preserves Param.
	streamBody := `{"error":{"code":400,"message":"bad temperature","details":[{"@type":"type.googleapis.com/google.rpc.BadRequest","fieldViolations":[{"field":"temperature","description":"bad"}]}]}}`
	evs, ferr := oc.NewStreamDecoder().Feed("", streamBody)
	if ferr != nil || len(evs) == 0 || evs[0].Err == nil {
		t.Fatalf("stream error feed failed: ferr=%v evs=%d", ferr, len(evs))
	}
	if evs[0].Err.Param != "temperature" {
		t.Errorf("stream error Param = %q, want temperature", evs[0].Err.Param)
	}
}
