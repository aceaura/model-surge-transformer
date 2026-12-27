package ratelimit

import (
	"math"
	"testing"
	"time"
)

func TestR49RetryAfterMsParsed(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want time.Time
	}{
		{"整数毫秒", "2500", base.Add(2500 * time.Millisecond)},
		{"小数毫秒", "1500.5", base.Add(1500*time.Millisecond + 500*time.Microsecond)},
		{"亚秒毫秒不抬到1s", "250", base.Add(250 * time.Millisecond)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ResetAt(header("Retry-After-Ms", tc.raw), base)
			if !got.Equal(tc.want) {
				t.Fatalf("ResetAt(retry-after-ms=%q) = %v, want %v", tc.raw, got, tc.want)
			}
		})
	}
}

func TestR49RetryAfterMsEarliestAndFallback(t *testing.T) {
	// 与官方 SDK 一致的场景：retry-after-ms: 2500 比 Retry-After: 30 更早，应采信 2.5s。
	h := header("Retry-After", "30", "Retry-After-Ms", "2500")
	if got, want := ResetAt(h, base), base.Add(2500*time.Millisecond); !got.Equal(want) {
		t.Fatalf("ResetAt = %v, want %v", got, want)
	}
	// retry-after-ms 坏值时回落到合法的 Retry-After，不被坏值连累。
	h2 := header("Retry-After", "12", "Retry-After-Ms", "soon")
	if got, want := ResetAt(h2, base), base.Add(12*time.Second); !got.Equal(want) {
		t.Fatalf("ResetAt fallback = %v, want %v", got, want)
	}
	// retry-after-ms 非正值视为未说。
	for _, raw := range []string{"0", "-5", "", "NaN", "+Inf"} {
		if got := ResetAt(header("Retry-After-Ms", raw), base); !got.IsZero() {
			t.Fatalf("ResetAt(retry-after-ms=%q) = %v, want 零值", raw, got)
		}
	}
}

func TestR49OffsetFromRejectsNonFiniteAndOverflow(t *testing.T) {
	for _, secs := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), 0, -1} {
		if got := offsetFrom(secs, base); !got.IsZero() {
			t.Fatalf("offsetFrom(%v) = %v, want 零值", secs, got)
		}
	}
	for _, secs := range []float64{1e20, 1e30} {
		if got := offsetFrom(secs, base); trustworthy(got, base) {
			t.Fatalf("offsetFrom(%v) = %v 落在可采信地平线内", secs, got)
		}
	}
	// 端到端：巨大 Retry-After 不产出可信时刻。
	if got := ResetAt(header("Retry-After", "1e20"), base); !got.IsZero() {
		t.Fatalf("ResetAt(Retry-After=1e20) = %v, want 零值", got)
	}
}
