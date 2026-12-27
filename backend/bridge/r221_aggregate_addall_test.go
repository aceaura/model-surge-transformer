package bridge_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/bridge"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// r221AggregateSSEViaAddAll 复刻 adminapi dry-run（admin.go）与既有聚合路径的标准用法：
// s.Events 批量产出事件交给 a.AddAll，EOF 后 s.FinishEvents() 尾部同样经 a.AddAll 汇入。
func r221AggregateSSEViaAddAll(t *testing.T, proto string, frames [][2]string) (*bridge.Aggregate, *ir.Response) {
	t.Helper()
	oc, ok := codec.Outbound(proto)
	if !ok {
		t.Fatalf("outbound %s not registered", proto)
	}
	s := bridge.New(oc.NewStreamDecoder(), nil)
	var a bridge.Aggregate
	for _, f := range frames {
		evs, err := s.Events(f[0], f[1])
		if err != nil {
			t.Fatalf("Events(%s) error: %v", f[0], err)
		}
		a.AddAll(evs)
	}
	a.AddAll(s.FinishEvents())
	return &a, a.Response()
}

// TestR221AggregateAddAllPositiveControl 是正控：正常流经 AddAll 聚合无 LastError、正文与用量齐全。
func TestR221AggregateAddAllPositiveControl(t *testing.T) {
	a, resp := r221AggregateSSEViaAddAll(t, codec.ProtocolAnthropic, [][2]string{
		{"message_start", `{"type":"message_start","message":{"id":"m_ok","type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":11,"output_tokens":1}}}`},
		{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"fine"}}`},
		{"content_block_stop", `{"type":"content_block_stop","index":0}`},
		{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}}`},
		{"message_stop", `{"type":"message_stop"}`},
	})
	if a.LastError() != nil {
		t.Fatalf("LastError on normal stream = %v, want nil", a.LastError())
	}
	if resp.StopReason != ir.StopEndTurn || resp.Usage.InputTokens != 11 || resp.Usage.OutputTokens != 4 {
		t.Fatalf("unexpected aggregated response: stop=%s usage=%+v", resp.StopReason, resp.Usage)
	}
	var text string
	for _, b := range resp.Content {
		if b.Type == ir.BlockText {
			text += b.Text
		}
	}
	if !strings.Contains(text, "fine") {
		t.Fatalf("aggregated text = %q", text)
	}
}

// TestR221AggregateAddAllRecordsBatchedErrors 验证批量入口 AddAll 与单事件入口 Add 一样，
// 不会漏记 EvError 到 LastError（覆盖 FinishEvents 尾部 EvError 与 Feed 批次内 EvError）。
func TestR221AggregateAddAllRecordsBatchedErrors(t *testing.T) {
	t.Run("gemini_malformed_finish_tail", func(t *testing.T) {
		frames := [][2]string{
			{"", `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"oops"}]}}]}`},
			{"", `{"candidates":[{"index":0,"finishReason":"MALFORMED_FUNCTION_CALL","finishMessage":"bad call"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"totalTokenCount":15}}`},
		}
		oc, _ := codec.Outbound(codec.ProtocolGemini)
		// 同损对照：非流式解码拒绝这份上游响应。
		if _, _, err := oc.(codec.LossyResponseDecoder).DecodeResponseLossy([]byte(
			`{"candidates":[{"index":0,"finishReason":"MALFORMED_FUNCTION_CALL","finishMessage":"bad call","content":{"role":"model","parts":[{"text":"oops"}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"totalTokenCount":15}}`,
		)); err == nil {
			t.Fatal("non-stream control expected error for MALFORMED_FUNCTION_CALL without usable tool")
		}
		a, _ := r221AggregateSSEViaAddAll(t, codec.ProtocolGemini, frames)
		last := a.LastError()
		if last == nil {
			t.Fatalf("AddAll dropped batched EvError: LastError() = nil after Gemini MALFORMED_FUNCTION_CALL stream (Events/FinishEvents batches)")
		}
		if last.Kind != ir.ErrUpstream || last.Code != "malformed_function_call" || !last.Retryable {
			t.Fatalf("LastError = %+v, want ErrUpstream code=malformed_function_call retryable=true", last)
		}
	})

	t.Run("anthropic_premature_eof_tail", func(t *testing.T) {
		a, _ := r221AggregateSSEViaAddAll(t, codec.ProtocolAnthropic, [][2]string{
			{"message_start", `{"type":"message_start","message":{"id":"m_cut","type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":8,"output_tokens":1}}}`},
			{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial"}}`},
		})
		last := a.LastError()
		if last == nil {
			t.Fatalf("AddAll dropped FinishEvents premature-EOF EvError: LastError() = nil")
		}
		if last.Code != "stream_premature_eof" || last.StatusCode != 502 || !last.Retryable {
			t.Fatalf("LastError = %+v, want stream_premature_eof 502 retryable", last)
		}
	})

	t.Run("add_then_addall_consistency", func(t *testing.T) {
		oc, _ := codec.Outbound(codec.ProtocolAnthropic)
		s := bridge.New(oc.NewStreamDecoder(), nil)
		evs := []ir.Event{}
		for _, f := range [][2]string{
			{"message_start", `{"type":"message_start","message":{"id":"m_cut2","type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":8,"output_tokens":1}}}`},
			{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial"}}`},
		} {
			got, err := s.Events(f[0], f[1])
			if err != nil {
				t.Fatalf("Events: %v", err)
			}
			evs = append(evs, got...)
		}
		evs = append(evs, s.FinishEvents()...)

		var byAdd bridge.Aggregate
		for _, ev := range evs {
			byAdd.Add(ev)
		}
		var byAddAll bridge.Aggregate
		byAddAll.AddAll(evs)

		if byAdd.LastError() == nil {
			t.Fatal("test setup broken: single Add did not record EvError")
		}
		got, want := byAddAll.LastError(), byAdd.LastError()
		if (got == nil) != (want == nil) || (got != nil && !reflect.DeepEqual(*got, *want)) {
			t.Fatalf("AddAll LastError = %+v, single Add LastError = %+v (AddAll must route through Add)", got, want)
		}
	})
}
