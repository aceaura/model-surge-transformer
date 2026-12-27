package responses

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// TestResponsesErrorSequenceMonotonic 对齐 F-09 / §20.6.4 单帧终态原则：
// EvError 只发一条经 e.frame() 的 response.failed（sequence_number 接续递增、
// 不回退 0），无独立裸 error 事件、无 response.completed，且内嵌 error.code
// 落在官方 21 值 Literal 内、usage 完整、param 原样保留。
func TestResponsesErrorSequenceMonotonic(t *testing.T) {
	err := ir.NewError(ir.ErrUpstream, 529, "overloaded_error", "upstream overloaded")
	err.Param = "model"
	cases := []struct {
		name string
		err  *ir.Error
		want string
	}{
		{"overloaded to server_error", err, "server_error"},
		{"rate limit", ir.NewError(ir.ErrRateLimit, 429, "", "too many"), "rate_limit_exceeded"},
		{"auth non-retry invalid_prompt", ir.NewError(ir.ErrAuth, 401, "", "bad key"), "invalid_prompt"},
		{"context exceeded non-retry", ir.NewError(ir.ErrContextExceeded, 400, "", "too long"), "invalid_prompt"},
		{"bio policy preserved", func() *ir.Error { e := ir.NewError(ir.ErrContentFilter, 400, "bio_policy", "policy"); return e }(), "bio_policy"},
		{"vector store timeout preserved", func() *ir.Error { e := ir.NewError(ir.ErrTimeout, 504, "vector_store_timeout", "vs timeout"); return e }(), "vector_store_timeout"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newStreamEncoder()
			var chunks [][]byte
			push := func(ev ir.Event) {
				out, encErr := e.Encode(ev)
				if encErr != nil {
					t.Fatal(encErr)
				}
				chunks = append(chunks, out...)
			}
			push(ir.Event{Type: ir.EvMessageStart, MessageID: "resp_err1", Model: "gpt"})
			push(ir.Event{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockText}})
			push(ir.Event{Type: ir.EvTextDelta, Index: 0, Text: "partial"})
			push(ir.Event{Type: ir.EvError, Err: tc.err})
			push(ir.Event{Type: ir.EvMessageStop}) // errored 后必须静默，不得补 completed

			frames := decodeAllStreamFrames(t, chunks)
			lastSeq := -1
			sawFailed := 0
			for fi, f := range frames {
				var seq int
				_ = json.Unmarshal(f.Raw["sequence_number"], &seq)
				if seq != lastSeq+1 {
					t.Fatalf("sequence_number 非连续：got %d after %d", seq, lastSeq)
				}
				lastSeq = seq
				switch f.Type {
				case evError, evCompleted, evIncomplete:
					t.Fatalf("错误流禁止出现 %s：%s", f.Type, f.DataStr)
				case evFailed:
					sawFailed++
					if fi != len(frames)-1 {
						t.Fatal("response.failed 必须是最后一帧")
					}
					var resp map[string]json.RawMessage
					_ = json.Unmarshal(f.Raw["response"], &resp)
					if rawString(t, resp, "status") != "failed" {
						t.Fatalf("status = %s", resp["status"])
					}
					if rawString(t, resp, "id") != "resp_err1" {
						t.Fatalf("failed response.id 必须与 created 一致：%s", resp["id"])
					}
					var er map[string]json.RawMessage
					if uErr := json.Unmarshal(resp["error"], &er); uErr != nil {
						t.Fatal(uErr)
					}
					if got := rawString(t, er, "code"); got != tc.want {
						t.Fatalf("error.code = %q, want %q", got, tc.want)
					}
					if !responsesFailedCodes[rawString(t, er, "code")] {
						t.Fatalf("code 不在 21 值集合内")
					}
					rawString(t, er, "message")
					if tc.err.Param != "" {
						rawString(t, er, "param")
					}
					var usage map[string]json.RawMessage
					_ = json.Unmarshal(resp["usage"], &usage)
					for _, k := range []string{"input_tokens", "output_tokens", "total_tokens", "input_tokens_details", "output_tokens_details"} {
						if _, ok := usage[k]; !ok {
							t.Fatalf("failed usage 缺 %s：%s", k, resp["usage"])
						}
					}
				}
			}
			if sawFailed != 1 {
				t.Fatalf("response.failed 条数 = %d, want 1", sawFailed)
			}
		})
	}

	// param 必须原样带进 response.failed.response.error.param。
	e := newStreamEncoder()
	_, _ = e.Encode(ir.Event{Type: ir.EvMessageStart, Model: "gpt"})
	out, err2 := e.Encode(ir.Event{Type: ir.EvError, Err: err})
	if err2 != nil {
		t.Fatal(err2)
	}
	joined := string(out[len(out)-1])
	if !strings.Contains(joined, `"param":"model"`) {
		t.Fatalf("response.failed 未带 param：%s", joined)
	}
}

func TestResponsesOpenHTTPErrCodeNotClosedLiteral(t *testing.T) {
	// HTTP 顶层 RenderError 的 code 是开放字符串，保留上游原始码或稳定映射。
	e := ir.NewError(ir.ErrInvalidRequest, 400, "", "bad")
	e.Param = "temperature"
	_, body := RenderError(e)
	var env map[string]map[string]json.RawMessage
	_ = json.Unmarshal(body, &env)
	if rawString(t, env["error"], "param") != "temperature" {
		t.Fatalf("HTTP RenderError 应保留 param")
	}
	if got := rawString(t, env["error"], "code"); got != "invalid_request" {
		t.Fatalf("code = %q", got)
	}
	ce := ir.NewError(ir.ErrContextExceeded, 400, "", "too long")
	_, cbody := RenderError(ce)
	_ = json.Unmarshal(cbody, &env)
	if got := rawString(t, env["error"], "code"); got != "context_length_exceeded" {
		t.Fatalf("ErrContextExceeded HTTP code = %q, want context_length_exceeded", got)
	}
}
