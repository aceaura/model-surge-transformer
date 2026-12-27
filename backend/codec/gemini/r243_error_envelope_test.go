package gemini_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR241RACanonicalStringCodePermissionDenied(t *testing.T) {
	body := []byte(`{"error":{"code":"PERMISSION_DENIED","message":"caller lacks permission"}}`)
	ie := gemini.DecodeError(200, nil, body)
	if ie.Kind != ir.ErrAuth || ie.StatusCode != http.StatusForbidden || ie.Code != "PERMISSION_DENIED" {
		t.Fatalf("PERMISSION_DENIED enum code: got kind=%s status=%d code=%q, want kind=authentication status=403 code=PERMISSION_DENIED", ie.Kind, ie.StatusCode, ie.Code)
	}
	if rs, _ := gemini.RenderError(ie); rs != http.StatusForbidden {
		t.Fatalf("RenderError status: got %d, want 403", rs)
	}
}

func TestR241RACanonicalStringCodeUnavailable(t *testing.T) {
	body := []byte(`{"error":{"code":"UNAVAILABLE","message":"backend temporarily overloaded"}}`)
	ie := gemini.DecodeError(0, nil, body)
	if ie.Kind != ir.ErrUpstream || ie.StatusCode != http.StatusServiceUnavailable || ie.Code != "UNAVAILABLE" {
		t.Fatalf("UNAVAILABLE enum code: got kind=%s status=%d code=%q, want kind=upstream status=503 code=UNAVAILABLE", ie.Kind, ie.StatusCode, ie.Code)
	}
}

func TestR241RACanonicalStringCodeFailedPrecondition(t *testing.T) {
	body := []byte(`{"error":{"code":"FAILED_PRECONDITION","message":"request precondition failed"}}`)
	ie := gemini.DecodeError(200, nil, body)
	if ie.StatusCode != http.StatusBadRequest || ie.Code != "FAILED_PRECONDITION" || ie.Kind != ir.ErrInvalidRequest {
		t.Fatalf("FAILED_PRECONDITION enum code: got kind=%s status=%d code=%q, want kind=invalid_request status=400 code=FAILED_PRECONDITION", ie.Kind, ie.StatusCode, ie.Code)
	}
}

func TestR241RACodeOnlyCanonicalBody(t *testing.T) {
	body := []byte(`{"error":{"code":"RESOURCE_EXHAUSTED"}}`)
	ie := gemini.DecodeError(200, nil, body)
	if ie.Kind != ir.ErrRateLimit || ie.StatusCode != http.StatusTooManyRequests || ie.Code != "RESOURCE_EXHAUSTED" {
		t.Fatalf("code-only error body: got kind=%s status=%d code=%q msg=%q, want rate_limit/429/RESOURCE_EXHAUSTED", ie.Kind, ie.StatusCode, ie.Code, ie.Message)
	}
}

func TestR241RASnakeCaseRetryDelayMessageLess(t *testing.T) {
	body := []byte(`{"error":{"code":8,"status":"RESOURCE_EXHAUSTED","details":[{"@type":"type.googleapis.com/google.rpc.RetryInfo","retry_delay":"9s"}]}}`)
	ie := gemini.DecodeError(http.StatusTooManyRequests, http.Header{}, body)
	if ie.Kind != ir.ErrRateLimit || ie.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("kind/status: got %s/%d, want rate_limit/429", ie.Kind, ie.StatusCode)
	}
	if ie.RetryAfter.IsZero() {
		t.Fatalf("snake_case retry_delay on message-less error lost RetryAfter")
	}
	d := time.Until(ie.RetryAfter)
	if d < 7*time.Second || d > 11*time.Second {
		t.Fatalf("RetryAfter window: got %v, want ~9s", d)
	}
}

func TestR241RASnakeCaseFieldViolationsParam(t *testing.T) {
	body := []byte(`{"error":{"code":3,"status":"INVALID_ARGUMENT","details":[{"@type":"type.googleapis.com/google.rpc.BadRequest","field_violations":[{"field":"contents.0.parts.0.text"}]}]}}`)
	ie := gemini.DecodeError(http.StatusBadRequest, nil, body)
	if ie.Kind != ir.ErrInvalidRequest || ie.StatusCode != http.StatusBadRequest {
		t.Fatalf("kind/status: got %s/%d, want invalid_request/400", ie.Kind, ie.StatusCode)
	}
	if ie.Param != "contents.0.parts.0.text" {
		t.Fatalf("snake_case field_violations param: got %q, want %q", ie.Param, "contents.0.parts.0.text")
	}
}

func TestR241RAMessageLessStatusEnumHTTP200(t *testing.T) {
	body := []byte(`{"error":{"code":8,"status":"RESOURCE_EXHAUSTED"}}`)
	ie := gemini.DecodeError(http.StatusOK, nil, body)
	if ie.Kind != ir.ErrRateLimit || ie.StatusCode != http.StatusTooManyRequests || ie.Code != "RESOURCE_EXHAUSTED" {
		t.Fatalf("message-less numeric code/status: got kind=%s status=%d code=%q, want rate_limit/429/RESOURCE_EXHAUSTED", ie.Kind, ie.StatusCode, ie.Code)
	}
}

func TestR241RAProtoJSONCamelCaseWinsOverSnake(t *testing.T) {
	body := []byte(`{"error":{"code":8,"status":"RESOURCE_EXHAUSTED","details":[{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"12s","retry_delay":"2s"}]}}`)
	ie := gemini.DecodeError(http.StatusTooManyRequests, nil, body)
	if ie.RetryAfter.IsZero() {
		t.Fatalf("expected RetryAfter from camelCase retryDelay, got zero")
	}
	d := time.Until(ie.RetryAfter)
	if d < 10*time.Second || d > 14*time.Second {
		t.Fatalf("camelCase retryDelay must win over retry_delay: got %v, want ~12s", d)
	}
}

func TestR241RAPositiveNumericHTTPCodeAndStatus(t *testing.T) {
	h := http.Header{}
	h.Set("Retry-After", "11")
	body := []byte(`{"error":{"code":429,"message":"quota exceeded","status":"RESOURCE_EXHAUSTED"}}`)
	ie := gemini.DecodeError(http.StatusTooManyRequests, h, body)
	if ie.Kind != ir.ErrRateLimit || ie.StatusCode != http.StatusTooManyRequests || !strings.Contains(ie.Message, "quota exceeded") {
		t.Fatalf("numeric HTTP 429 error regressed: %+v", ie)
	}
	if ie.RetryAfter.IsZero() {
		t.Fatalf("expected Retry-After header preserved")
	}
}

func TestR241RAPositiveLowercaseOpenAIStringCode(t *testing.T) {
	body := []byte(`{"error":{"code":"rate_limit_exceeded","message":"slow down"}}`)
	ie := gemini.DecodeError(200, nil, body)
	if ie.Kind != ir.ErrRateLimit || ie.StatusCode != http.StatusTooManyRequests || ie.Code != "rate_limit_exceeded" {
		t.Fatalf("lowercase OpenAI-style code regressed: kind=%s status=%d code=%q", ie.Kind, ie.StatusCode, ie.Code)
	}
}

func TestR241RAPositiveErrorInfoDetailIgnored(t *testing.T) {
	body := []byte(`{"error":{"code":8,"message":"quota","status":"RESOURCE_EXHAUSTED","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","retryDelay":"30s"},{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"0s"}]}}`)
	ie := gemini.DecodeError(http.StatusTooManyRequests, nil, body)
	if !ie.RetryAfter.IsZero() {
		t.Fatalf("ErrorInfo retryDelay or zero RetryInfo must not set RetryAfter, got %v", ie.RetryAfter)
	}
}
