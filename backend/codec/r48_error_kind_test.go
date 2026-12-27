package codec

import (
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR48TimeoutAndBillingErrorCodesClassified(t *testing.T) {
	cases := []struct {
		code string
		want ir.ErrorKind
	}{
		{"timeout_error", ir.ErrTimeout},
		{"TIMEOUT_ERROR", ir.ErrTimeout},
		{"billing_error", ir.ErrRateLimit},
	}
	for _, tc := range cases {
		if got := KindFor(0, tc.code, "x"); got != tc.want {
			t.Errorf("KindFor(0, %q) = %q, want %q", tc.code, got, tc.want)
		}
		if got, _ := KindForCodeAndType(0, tc.code, "", "x"); got != tc.want {
			t.Errorf("KindForCodeAndType(0, %q) = %q, want %q", tc.code, got, tc.want)
		}
	}
	// HTTP 402 billing_error 与流内 billing_error 分类一致。
	if got := KindFor(402, "billing_error", "quota"); got != ir.ErrRateLimit {
		t.Fatalf("HTTP 402 billing_error kind = %q, want ErrRateLimit", got)
	}
}
