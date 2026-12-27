package responses

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// 非流式 DecodeResponseLossy 已拒绝 failed/cancelled 与非空 error（statusfidelity_test.go），
// 流式终态帧（response.completed / response.incomplete）内嵌这些失败信号时同样不得
// 伪装成 StopEndTurn 的正常完成（uni-api semantic_failure 同判据）。
func TestResponsesStreamTerminalSemanticFailure(t *testing.T) {
	cases := []struct {
		name        string
		eventType   string
		body        string
		wantSubstr  string
		wantKind    ir.ErrorKind
		wantRetryOK bool
	}{
		{
			name:       "completed carrying failed status and error",
			eventType:  evCompleted,
			body:       `{"type":"response.completed","response":{"id":"r1","status":"failed","error":{"code":"server_error","message":"model exploded"}}}`,
			wantSubstr: "model exploded",
		},
		{
			name:       "completed carrying non-empty error without failed status",
			eventType:  evCompleted,
			body:       `{"type":"response.completed","response":{"id":"r1","status":"completed","error":{"code":"rate_limit_exceeded","message":"quota exceeded"}}}`,
			wantSubstr: "quota exceeded",
		},
		{
			name:       "incomplete carrying failed status",
			eventType:  evIncomplete,
			body:       `{"type":"response.incomplete","response":{"id":"r1","status":"failed"}}`,
			wantSubstr: "failed",
		},
		{
			name:       "completed carrying cancelled status without error",
			eventType:  evCompleted,
			body:       `{"type":"response.completed","response":{"id":"r1","status":"cancelled"}}`,
			wantSubstr: "cancelled",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newStreamDecoder()
			evs, err := d.Feed(tc.eventType, tc.body)
			if err != nil {
				t.Fatalf("Feed: %v", err)
			}
			var errEvs int
			for _, ev := range evs {
				switch ev.Type {
				case ir.EvError:
					errEvs++
					if !strings.Contains(ev.Err.Message, tc.wantSubstr) {
						t.Fatalf("error message = %q, want substring %q", ev.Err.Message, tc.wantSubstr)
					}
				case ir.EvMessageStop, ir.EvMessageDelta:
					t.Fatalf("failed terminal must not emit normal stop/delta: %+v", ev)
				}
			}
			if errEvs != 1 {
				t.Fatalf("expected exactly 1 EvError, got %d (%+v)", errEvs, evs)
			}
			// 锁死 IR 输出：后续 completed 或 Finish 不得补正常收尾。
			after, err := d.Feed(evCompleted, `{"type":"response.completed","response":{"id":"r1","status":"completed"}}`)
			if err != nil || len(after) != 0 {
				t.Fatalf("post-failure completed leaked events: %+v err=%v", after, err)
			}
			if fin := d.Finish(); len(fin) != 0 {
				t.Fatalf("Finish leaked events after failed terminal: %+v", fin)
			}
		})
	}
}

func TestResponsesStreamNormalCompletedNotMisclassified(t *testing.T) {
	d := newStreamDecoder()
	if _, err := d.Feed(evCompleted, `{"type":"response.completed","response":{"id":"r1","status":"completed","error":null}}`); err != nil {
		t.Fatal(err)
	}
	var last *ir.Event
	d2 := newStreamDecoder()
	evs, err := d2.Feed(evIncomplete, `{"type":"response.incomplete","response":{"id":"r2","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"}}}`)
	if err != nil {
		t.Fatal(err)
	}
	for i := range evs {
		last = &evs[i]
	}
	if last == nil || last.Type != ir.EvMessageStop {
		t.Fatalf("normal incomplete last event = %+v, want EvMessageStop", last)
	}
	var sawDelta bool
	for _, ev := range evs {
		if ev.Type == ir.EvMessageDelta {
			sawDelta = true
			if ev.StopReason != ir.StopMaxTokens {
				t.Fatalf("stop reason = %q, want max_tokens", ev.StopReason)
			}
		}
	}
	if !sawDelta {
		t.Fatal("normal incomplete missing EvMessageDelta")
	}
}
