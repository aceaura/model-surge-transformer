package gemini

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// TestStreamErrorHasNumericCodeAndLosslessKind 回归官方 google-genai 契约：
// 流内错误帧必须带非零数值 code（SDK 直接拿它做 400<=code 比较），
// 同时本族解码器经 status 串仍精确还原细分 ErrorKind。
func TestStreamErrorHasNumericCodeAndLosslessKind(t *testing.T) {
	cases := []struct {
		err      *ir.Error
		wantKind ir.ErrorKind
	}{
		{ir.NewError(ir.ErrContextExceeded, 400, "context_length_exceeded", "input token count exceeds limit"), ir.ErrContextExceeded},
		{ir.NewError(ir.ErrContentFilter, 400, "", "blocked by policy"), ir.ErrContentFilter},
		{ir.NewError(ir.ErrTimeout, 504, "", "deadline exceeded"), ir.ErrTimeout},
		{ir.NewError(ir.ErrRateLimit, 429, "", "quota exceeded"), ir.ErrRateLimit},
		{ir.NewError(ir.ErrUpstream, 502, "stream_premature_eof", "upstream stream ended prematurely"), ir.ErrUpstream},
	}
	for _, tc := range cases {
		frames := RenderStreamError(tc.err)
		if len(frames) != 1 {
			t.Fatalf("frames = %d, want 1", len(frames))
		}
		var raw struct {
			Error struct {
				Code    int    `json:"code"`
				Status  string `json:"status"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(string(frames[0]), "data:"))), &raw); err != nil {
			t.Fatalf("unmarshal %s: %v", frames[0], err)
		}
		if raw.Error.Code < 400 {
			t.Fatalf("stream error missing numeric HTTP code: %s", frames[0])
		}
		got := convertError(0, &wireError{Code: raw.Error.Code, Status: raw.Error.Status, Message: raw.Error.Message})
		if got.Kind != tc.wantKind {
			t.Errorf("status=%s code=%d kind=%s, want %s", raw.Error.Status, raw.Error.Code, got.Kind, tc.wantKind)
		}
	}
}
