package ratelimit

import (
	"testing"
	"time"
)

func TestR52FromMessageParsesUnitsAndTakesEarliest(t *testing.T) {
	base := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		msg  string
		want time.Duration // 相对 now 的期望偏移；0 表示零值
	}{
		{"秒小数", "Rate limit reached. Please try again in 1.5s.", 1500 * time.Millisecond},
		{"毫秒抬下限", "try again in 120ms", time.Second},
		{"毫秒超1s", "try again in 2500ms", 2500 * time.Millisecond},
		{"分钟", "Retry after 2m", 2 * time.Minute},
		{"分钟英文", "please retry after 1.5 minutes", 90 * time.Second},
		{"多句取最早", "try again in 10s, or retry after 3s", 3 * time.Second},
		{"大小写与空格", "Please TRY AGAIN IN   4S.", 4 * time.Second},
		{"无单位不匹配", "try again in 5", 0},
		{"无短语不匹配", "limit resets in 5s", 0},
		{"零秒", "try again in 0s", 0},
		{"负号不匹配", "try again in -3s", 0},
		{"超24h地平线", "try again in 90000s", 0},
		{"普通文本", "invalid prompt", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := FromMessage(tc.msg, base)
			if tc.want == 0 {
				if !got.IsZero() {
					t.Fatalf("FromMessage(%q) = %v, want 零值", tc.msg, got)
				}
				return
			}
			// 内部比较 now.Add 时存在微小时间差，用区间容差断言。
			lo := base.Add(tc.want)
			if got.Before(lo.Add(-5*time.Millisecond)) || got.After(lo.Add(5*time.Millisecond)) {
				t.Fatalf("FromMessage(%q) = %v, want ~%v", tc.msg, got, lo)
			}
		})
	}
}
