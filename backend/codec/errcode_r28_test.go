package codec

import (
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestKindForCodeAndTypeR28(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		code, typ  string
		msg        string
		wantKind   ir.ErrorKind
		wantStatus int
	}{
		{"code beats generic type", 0, "context_length_exceeded", "invalid_request_error", "too long", ir.ErrContextExceeded, 0},
		{"numeric code 429 at status 0", 0, "429", "invalid_request_error", "slow", ir.ErrRateLimit, 429},
		{"numeric code 429 at status 200", 200, "429", "", "slow", ir.ErrRateLimit, 429},
		{"numeric code 401 fills status", 0, "401", "", "bad key", ir.ErrAuth, 401},
		{"numeric code 400 with overflow msg", 0, "400", "", "maximum context length exceeded", ir.ErrContextExceeded, 400},
		{"type fallback when code unknown", 0, "vendor_custom", "rate_limit_error", "slow", ir.ErrRateLimit, 0},
		{"type fallback overflow refinement", 0, "", "invalid_request_error", "prompt is too long for context", ir.ErrContextExceeded, 0},
		{"real HTTP status beats generic type", 503, "", "invalid_request_error", "down", ir.ErrUpstream, 503},
		{"specific code beats inconsistent HTTP 400", 400, "context_length_exceeded", "invalid_request_error", "too long", ir.ErrContextExceeded, 400},
	}
	for _, tc := range cases {
		k, st := KindForCodeAndType(tc.status, tc.code, tc.typ, tc.msg)
		if k != tc.wantKind || st != tc.wantStatus {
			t.Errorf("%s: KindForCodeAndType(%d,%q,%q) = (%v,%d), want (%v,%d)",
				tc.name, tc.status, tc.code, tc.typ, k, st, tc.wantKind, tc.wantStatus)
		}
	}
}
