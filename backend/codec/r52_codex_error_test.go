package codec_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR52CodexErrorCodesClassified(t *testing.T) {
	cases := []struct {
		httpSt   int
		code     string
		wantKind ir.ErrorKind
		wantSt   int
	}{
		{0, "slow_down", ir.ErrRateLimit, 0},
		{0, "credit_balance_exhausted", ir.ErrRateLimit, 0},
		{0, "api_key_spend_limit_exceeded", ir.ErrRateLimit, 0},
		{0, "project_spend_limit_exceeded", ir.ErrRateLimit, 0},
		{0, "organization_spend_limit_exceeded", ir.ErrRateLimit, 0},
		{0, "invalid_prompt", ir.ErrInvalidRequest, 0},
		{0, "server_is_overloaded", ir.ErrUpstream, 529},
		{0, "policy_capacity_unavailable", ir.ErrUpstream, 529},
		{503, "server_is_overloaded", ir.ErrUpstream, 503},
	}
	for _, tc := range cases {
		kind, effStatus := codec.KindForCodeAndType(tc.httpSt, tc.code, "", "some message")
		if kind != tc.wantKind || effStatus != tc.wantSt {
			t.Errorf("KindForCodeAndType(%d, %q) = (%v, %d), want (%v, %d)",
				tc.httpSt, tc.code, kind, effStatus, tc.wantKind, tc.wantSt)
		}
	}
}

func TestR52HTTPDecodeErrorMessageRetryHint(t *testing.T) {
	rerr, ok := codec.Outbound("responses")
	if !ok {
		t.Fatal("responses outbound missing")
	}
	err := rerr.DecodeError(429, http.Header{}, []byte(
		`{"error":{"message":"Rate limit reached, please try again in 1.5s.","type":"rate_limit_exceeded","code":"rate_limit_exceeded"}}`))
	if err.Kind != ir.ErrRateLimit {
		t.Fatalf("kind = %v", err.Kind)
	}
	d := time.Until(err.RetryAfter)
	if d < time.Second || d > 2*time.Second {
		t.Fatalf("RetryAfter 距今 %v，期望约 1.5s", d)
	}

	// 非可重试族不采信消息里的等待提示。
	irInvalid := rerr.DecodeError(400, http.Header{}, []byte(
		`{"error":{"message":"bad field, try again in 9s","type":"invalid_request_error","code":"invalid_request_error"}}`))
	if !irInvalid.RetryAfter.IsZero() {
		t.Fatalf("invalid_request 不应从消息提取 RetryAfter: %v", irInvalid.RetryAfter)
	}

	// 头比消息更早时取更早的头（2s 头 < 10s 消息）。
	h := http.Header{}
	h.Set("Retry-After", "2")
	errHdr := rerr.DecodeError(429, h, []byte(
		`{"error":{"message":"try again in 10s","type":"rate_limit_exceeded","code":"rate_limit_exceeded"}}`))
	if d := time.Until(errHdr.RetryAfter); d < time.Second || d > 3*time.Second {
		t.Fatalf("头更早时 RetryAfter 距今 %v，期望约 2s", d)
	}
}

func TestR52StreamFramesExtractRetryAfterAndRender(t *testing.T) {
	feeds := []struct {
		name    string
		upProto string
		frames  [][2]string
		wantK   ir.ErrorKind
		hasHint bool
	}{
		{"resp_slow_down", "responses", [][2]string{{"error", `{"type":"error","code":"slow_down","message":"throttled, try again in 2s"}`}}, ir.ErrRateLimit, true},
		{"resp_overloaded", "responses", [][2]string{{"error", `{"type":"error","code":"server_is_overloaded","message":"overloaded, try again in 3s"}`}}, ir.ErrUpstream, true},
		{"resp_failed", "responses", [][2]string{{"response.failed", `{"type":"response.failed","response":{"id":"r1","status":"failed","error":{"code":"server_is_overloaded","message":"overloaded, try again in 3s"}}}`}}, ir.ErrUpstream, true},
		{"anth_limit", "anthropic", [][2]string{{"error", `{"type":"error","error":{"type":"rate_limit_error","message":"throttled, try again in 2s"}}`}}, ir.ErrRateLimit, true},
		{"chat_slow_down", "chat_completions", [][2]string{{"", `{"error":{"type":"rate_limit_exceeded","code":"slow_down","message":"throttled, try again in 2s"}}`}}, ir.ErrRateLimit, true},
		{"gem_limit", "gemini", [][2]string{{"", `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"throttled, try again in 2s"}}`}}, ir.ErrRateLimit, true},
		{"resp_no_hint", "responses", [][2]string{{"error", `{"type":"error","code":"rate_limit_exceeded","message":"throttled"}`}}, ir.ErrRateLimit, false},
	}
	icA, _ := codec.Inbound("anthropic")
	icC, _ := codec.Inbound("chat_completions")
	icO, _ := codec.Inbound("responses")

	for _, tc := range feeds {
		t.Run(tc.name, func(t *testing.T) {
			oc, _ := codec.Outbound(tc.upProto)
			dec := oc.NewStreamDecoder()
			var got *ir.Error
			for _, f := range tc.frames {
				evs, _ := dec.Feed(f[0], f[1])
				for _, e := range evs {
					if e.Type == ir.EvError {
						got = e.Err
					}
				}
			}
			if got == nil {
				t.Fatalf("未产出 EvError")
			}
			if got.Kind != tc.wantK {
				t.Fatalf("kind = %v, want %v (err=%+v)", got.Kind, tc.wantK, got)
			}
			if tc.hasHint {
				d := time.Until(got.RetryAfter)
				if d < time.Second || d > 3500*time.Millisecond {
					t.Fatalf("RetryAfter 距今 %v，期望来自消息提示（1~3.5s）", d)
				}
			} else if !got.RetryAfter.IsZero() {
				t.Fatalf("无提示时不应编造 RetryAfter: %v", got.RetryAfter)
			}

			for _, ic := range []codec.InboundCodec{icA, icC, icO} {
				st, body := ic.RenderError(got)
				if st < 400 {
					t.Fatalf("RenderError status=%d body=%s", st, body)
				}
				if !json.Valid(body) {
					t.Fatalf("invalid JSON: %s", body)
				}
			}
			if tc.name == "resp_overloaded" {
				st, body := icA.RenderError(got)
				if st != 529 || !strings.Contains(string(body), `"overloaded_error"`) {
					t.Fatalf("Anthropic overload render = %d %s", st, body)
				}
				stC, bodyC := icC.RenderError(got)
				if stC != 529 || !strings.Contains(string(bodyC), `"server_is_overloaded"`) {
					t.Fatalf("Chat overload render = %d %s", stC, bodyC)
				}
			}
		})
	}
}
