package ratelimit_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	"github.com/aceaura/model-surge-transformer/backend/codec/ratelimit"
)

// 外部测试包（ratelimit_test）：跨族用例要 import anthropic/gemini，而它们经
// codec 间接 import ratelimit，内部包会成环。自带 r311vb* 助手，不复用内部
// base/header，避免与既有锁定用例的原点耦合。

func r311vbBase() time.Time { return time.Date(2026, 9, 19, 12, 0, 0, 0, time.UTC) }

func r311vbHeader(name, value string) http.Header {
	h := http.Header{}
	h.Set(name, value)
	return h
}

// 官方 anthropic-ratelimit-tokens-reset 是「当前生效的最严 token 限额」聚合窗
// 的复位时刻（RFC3339）。429 上可能只回它而不回分窗，ResetAt 必须读得到。
func TestR311VBTokensResetHeaderRead(t *testing.T) {
	now := r311vbBase()
	want := now.Add(90 * time.Second)
	h := r311vbHeader("anthropic-ratelimit-tokens-reset", want.Format(time.RFC3339))
	got := ratelimit.ResetAt(h, now)
	if !got.Equal(want) {
		t.Fatalf("ResetAt(tokens-reset) = %v, want %v（聚合窗复位须被读取）", got, want)
	}
}

// tokens-reset 与分窗并存时取最早：tokens-reset 更早须胜出。
func TestR311VBTokensResetEarliestWins(t *testing.T) {
	now := r311vbBase()
	early := now.Add(30 * time.Second)
	late := now.Add(120 * time.Second)
	h := http.Header{}
	h.Set("anthropic-ratelimit-tokens-reset", early.Format(time.RFC3339))
	h.Set("anthropic-ratelimit-input-tokens-reset", late.Format(time.RFC3339))
	got := ratelimit.ResetAt(h, now)
	if !got.Equal(early) {
		t.Fatalf("ResetAt = %v, want 最早的 tokens-reset %v", got, early)
	}
}

// anthropic.DecodeError 把 tokens-reset 带进 ir.Error.RetryAfter，调度层才有
// 显式退避截止时刻（WithRetryAfter 内部用 time.Now()，故用真实未来时刻）。
func TestR311VBDecodeErrorCarriesTokensReset(t *testing.T) {
	want := time.Now().Add(90 * time.Second).Truncate(time.Second)
	h := r311vbHeader("anthropic-ratelimit-tokens-reset", want.Format(time.RFC3339))
	err := anthropic.DecodeError(429, h,
		[]byte(`{"type":"error","error":{"type":"rate_limit_error","message":"slow down"}}`))
	if err == nil || err.RetryAfter.IsZero() {
		t.Fatalf("DecodeError 未带上 tokens-reset 退避时刻：%+v", err)
	}
	if !err.RetryAfter.Equal(want) {
		t.Fatalf("RetryAfter = %v, want %v", err.RetryAfter, want)
	}
}

// 跨族：anthropic 429 的 tokens-reset 经 gemini.RenderError 渲染成
// google.rpc.RetryInfo.retryDelay，Gemini 客户端才看得到重试截止。
func TestR311VBGeminiRenderRetryInfoFromTokensReset(t *testing.T) {
	want := time.Now().Add(90 * time.Second).Truncate(time.Second)
	h := r311vbHeader("anthropic-ratelimit-tokens-reset", want.Format(time.RFC3339))
	err := anthropic.DecodeError(429, h,
		[]byte(`{"type":"error","error":{"type":"rate_limit_error","message":"slow down"}}`))
	_, body := gemini.RenderError(err)
	if !strings.Contains(string(body), "google.rpc.RetryInfo") || !strings.Contains(string(body), "retryDelay") {
		t.Fatalf("gemini 错误体未渲染 RetryInfo：%s", body)
	}
}

// 控制：requests-reset 在修复前后都被读取（既有分窗不受影响）。
func TestR311VBRequestsResetStillRead(t *testing.T) {
	now := r311vbBase()
	want := now.Add(45 * time.Second)
	h := r311vbHeader("anthropic-ratelimit-requests-reset", want.Format(time.RFC3339))
	got := ratelimit.ResetAt(h, now)
	if !got.Equal(want) {
		t.Fatalf("ResetAt(requests-reset) = %v, want %v", got, want)
	}
}

// 控制：两个既有分窗取最早，修复前后皆然（不涉及 tokens-reset）。
func TestR311VBEarliestAcrossWindows(t *testing.T) {
	now := r311vbBase()
	early := now.Add(30 * time.Second)
	late := now.Add(120 * time.Second)
	h := http.Header{}
	h.Set("anthropic-ratelimit-requests-reset", early.Format(time.RFC3339))
	h.Set("anthropic-ratelimit-output-tokens-reset", late.Format(time.RFC3339))
	got := ratelimit.ResetAt(h, now)
	if !got.Equal(early) {
		t.Fatalf("ResetAt = %v, want 最早的 requests-reset %v", got, early)
	}
}
