package codec_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func w13Out(t *testing.T, name string) codec.OutboundCodec {
	t.Helper()
	oc, ok := codec.Outbound(name)
	if !ok {
		t.Fatalf("outbound %q not registered", name)
	}
	return oc
}

func w13In(t *testing.T, name string) codec.InboundCodec {
	t.Helper()
	ic, ok := codec.Inbound(name)
	if !ok {
		t.Fatalf("inbound %q not registered", name)
	}
	return ic
}

func TestW13KindForStatus200UsesBodyCodeAndNumericCode(t *testing.T) {
	cases := []struct {
		status int
		code   string
		msg    string
		want   ir.ErrorKind
	}{
		{http.StatusOK, "rate_limit_error", "slow down", ir.ErrRateLimit},
		{http.StatusOK, "rate_limit_exceeded", "slow down", ir.ErrRateLimit},
		{http.StatusOK, "model_not_found", "missing", ir.ErrNotFound},
		{http.StatusOK, "not_found_error", "missing", ir.ErrNotFound},
		{http.StatusOK, "429", "slow down", ir.ErrRateLimit},
		{0, "429", "slow down", ir.ErrRateLimit},
		{0, " 429 ", "slow down", ir.ErrRateLimit},
		{http.StatusOK, "404", "missing", ir.ErrNotFound},
		{http.StatusOK, "invalid_request_error", "prompt is too long", ir.ErrContextExceeded},
		// Real HTTP status (non-200) must still win over conflicting body code.
		{403, "rate_limit_exceeded", "forbidden", ir.ErrAuth},
		{429, "api_error", "quota", ir.ErrRateLimit},
		{401, "invalid_request_error", "auth", ir.ErrAuth},
	}
	for _, tc := range cases {
		if got := codec.KindFor(tc.status, tc.code, tc.msg); got != tc.want {
			t.Errorf("KindFor(%d, %q, %q) = %q, want %q", tc.status, tc.code, tc.msg, got, tc.want)
		}
	}
}

func TestW13FallbackErrorExtractsCode(t *testing.T) {
	cases := []struct {
		status   int
		body     string
		wantKind ir.ErrorKind
		wantCode string
	}{
		{200, `{"code":"rate_limit_exceeded","message":"too many requests"}`, ir.ErrRateLimit, "rate_limit_exceeded"},
		{0, `{"code":"model_not_found","message":"missing"}`, ir.ErrNotFound, "model_not_found"},
		{200, `{"code":429,"message":"too many requests"}`, ir.ErrRateLimit, "429"},
		{0, `{"error":{"code":429,"message":"too many requests"}}`, ir.ErrRateLimit, "429"},
		{200, `{"error":{"code":"model_not_found","message":"missing"}}`, ir.ErrNotFound, "model_not_found"},
		{200, `{"code":"429","msg":"too many"}`, ir.ErrRateLimit, "429"},
		// Non-scalar / boolean codes must not panic or be treated as numeric codes.
		{400, `{"code":true,"message":"bad"}`, ir.ErrInvalidRequest, ""},
	}
	for _, tc := range cases {
		err := codec.FallbackError(tc.status, []byte(tc.body))
		if err.Kind != tc.wantKind || err.Code != tc.wantCode {
			t.Errorf("FallbackError(%d, %s) = kind=%q code=%q, want kind=%q code=%q", tc.status, tc.body, err.Kind, err.Code, tc.wantKind, tc.wantCode)
		}
	}
}

func TestW13DecodeErrorRendersCorrectHTTPStatusAcrossProtocols(t *testing.T) {
	protos := []string{"anthropic", "chat_completions", "responses", "gemini"}
	cases := []struct {
		name       string
		upstreams  []string
		status     int
		body       string
		wantKind   ir.ErrorKind
		wantStatus int
	}{
		{
			name:       "anthropic rate_limit_error body over HTTP 200",
			upstreams:  []string{"anthropic"},
			status:     200,
			body:       `{"type":"error","error":{"type":"rate_limit_error","message":"Rate limit reached"}}`,
			wantKind:   ir.ErrRateLimit,
			wantStatus: 429,
		},
		{
			name:       "anthropic not_found_error body over HTTP 200",
			upstreams:  []string{"anthropic"},
			status:     200,
			body:       `{"type":"error","error":{"type":"not_found_error","message":"model not found"}}`,
			wantKind:   ir.ErrNotFound,
			wantStatus: 404,
		},
		{
			name:       "top-level string code over HTTP 200",
			upstreams:  protos,
			status:     200,
			body:       `{"code":"rate_limit_exceeded","message":"too many requests"}`,
			wantKind:   ir.ErrRateLimit,
			wantStatus: 429,
		},
		{
			name:       "top-level numeric code 429 over HTTP 200",
			upstreams:  protos,
			status:     200,
			body:       `{"code":429,"message":"too many requests"}`,
			wantKind:   ir.ErrRateLimit,
			wantStatus: 429,
		},
		{
			name:       "top-level string code model_not_found over HTTP 0",
			upstreams:  protos,
			status:     0,
			body:       `{"code":"model_not_found","message":"model does not exist"}`,
			wantKind:   ir.ErrNotFound,
			wantStatus: 404,
		},
		// Positive control: genuine HTTP 429 with a generic body stays 429.
		{
			name:       "control real HTTP 429 stays 429",
			upstreams:  []string{"anthropic"},
			status:     429,
			body:       `{"type":"error","error":{"type":"rate_limit_error","message":"rate limited"}}`,
			wantKind:   ir.ErrRateLimit,
			wantStatus: 429,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, up := range tc.upstreams {
				e := w13Out(t, up).DecodeError(tc.status, http.Header{}, []byte(tc.body))
				if e == nil {
					t.Fatalf("DecodeError(%s) returned nil", up)
				}
				if e.Kind != tc.wantKind {
					t.Errorf("upstream %s DecodeError(%d) kind = %q, want %q (body=%s)", up, tc.status, e.Kind, tc.wantKind, tc.body)
				}
				for _, down := range protos {
					rst, rbody := w13In(t, down).RenderError(e)
					if rst != tc.wantStatus {
						t.Errorf("up=%s down=%s RenderError status = %d, want %d (kind=%s, body=%s)", up, down, rst, tc.wantStatus, e.Kind, rbody)
					}
					if !json.Valid(rbody) {
						t.Errorf("up=%s down=%s RenderError body not valid JSON: %s", up, down, rbody)
					}
				}
			}
		})
	}
}
