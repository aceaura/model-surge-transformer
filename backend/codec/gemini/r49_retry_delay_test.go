package gemini

import (
	"encoding/json"
	"regexp"
	"testing"
	"time"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

var protoDurationRe = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?s$`)

func TestR49RenderErrorRetryDelayIsProtoDuration(t *testing.T) {
	cases := []struct {
		in   time.Duration
		want string
	}{
		{90 * time.Second, "90s"},
		{1500 * time.Millisecond, "1.5s"},
		{90250 * time.Millisecond, "90.25s"},
		{5 * time.Millisecond, "0.005s"},
		{2 * time.Minute, "120s"},
	}
	for _, tc := range cases {
		if got := protoDurationSeconds(tc.in); got != tc.want {
			t.Errorf("protoDurationSeconds(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// 端到端：90s 的 RetryAfter 渲染出的 retryDelay 必须是 "90s" 而不是 "1m30s"，
	// 且自家 decodeError 能重新读回这个时刻。
	e := ir.NewError(ir.ErrRateLimit, 429, "", "quota exceeded")
	e.RetryAfter = time.Now().Add(90 * time.Second)
	status, body := RenderError(e)
	if status != 429 {
		t.Fatalf("status = %d, want 429", status)
	}
	var env struct {
		Error struct {
			Details []struct {
				Type       string `json:"@type"`
				RetryDelay string `json:"retryDelay"`
			} `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range env.Error.Details {
		if d.Type == retryInfoType {
			found = true
			if !protoDurationRe.MatchString(d.RetryDelay) {
				t.Fatalf("retryDelay = %q 不符合 protojson Duration 格式", d.RetryDelay)
			}
		}
	}
	if !found {
		t.Fatalf("未找到 RetryInfo detail: %s", body)
	}
	ocG, ok := codec.Outbound("gemini")
	if !ok {
		t.Fatal("gemini outbound codec 未注册")
	}
	dec := ocG.DecodeError(429, nil, body)
	if dec == nil || dec.RetryAfter.IsZero() {
		t.Fatalf("解码端未读回 RetryAfter: %s", body)
	}
	d := time.Until(dec.RetryAfter)
	if d < 88*time.Second || d > 91*time.Second {
		t.Fatalf("回读的 RetryAfter 距今 %v, 期望约 90s", d)
	}
}
