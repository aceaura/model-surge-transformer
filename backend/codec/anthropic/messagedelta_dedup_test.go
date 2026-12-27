package anthropic_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func feedR150Stream(t *testing.T, frames [][2]string) ([]ir.Event, codec.StreamDecoder) {
	t.Helper()
	oc, ok := codec.Outbound("anthropic")
	if !ok {
		t.Fatal("anthropic outbound missing")
	}
	sd := oc.NewStreamDecoder()
	var all []ir.Event
	for _, f := range frames {
		evs, err := sd.Feed(f[0], f[1])
		if err != nil {
			t.Fatalf("Feed(%s) error: %v", f[0], err)
		}
		all = append(all, evs...)
	}
	all = append(all, sd.Finish()...)
	return all, sd
}

func TestR150DuplicateStopReasonMessageDeltaKeepsFirst(t *testing.T) {
	frames := [][2]string{
		{"message_start", `{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","content":[],"model":"claude-sonnet-4-6","stop_reason":null,"usage":{"input_tokens":10,"output_tokens":1}}}`},
		{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_1","name":"get_weather","input":{}}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"city\":\"Paris\"}"}}`},
		{"content_block_stop", `{"type":"content_block_stop","index":0}`},
		{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":15}}`},
		{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":15}}`},
		{"message_stop", `{"type":"message_stop"}`},
	}
	all, sd := feedR150Stream(t, frames)
	var deltas []ir.Event
	for _, ev := range all {
		if ev.Type == ir.EvMessageDelta {
			deltas = append(deltas, ev)
		}
	}
	if len(deltas) != 1 || deltas[0].StopReason != ir.StopToolUse {
		t.Fatalf("expected single EvMessageDelta with tool_use, got %+v", deltas)
	}
	if sn, ok := sd.(codec.StreamNotes); ok {
		if len(sn.Notes()) != 0 {
			t.Fatalf("expected no loss notes for duplicate message_delta, got %v", sn.Notes())
		}
	}

	// 中间夹 stop_reason:null 的 usage 进度帧同样只合并内部 usage、不重发 message_delta。
	frames2 := [][2]string{
		frames[0],
		{"message_delta", `{"type":"message_delta","delta":{"stop_reason":null},"usage":{"output_tokens":5}}`},
		frames[4],
		{"message_delta", `{"type":"message_delta","delta":{"stop_reason":null},"usage":{"output_tokens":18}}`},
		frames[5],
		frames[6],
	}
	all2, _ := feedR150Stream(t, frames2)
	nDelta := 0
	for _, ev := range all2 {
		if ev.Type == ir.EvMessageDelta {
			nDelta++
			if ev.StopReason != ir.StopToolUse {
				t.Fatalf("unexpected stop reason %q", ev.StopReason)
			}
		}
	}
	if nDelta != 1 {
		t.Fatalf("expected 1 EvMessageDelta, got %d", nDelta)
	}

	// 编码器侧防御：两个非空 StopReason 的 EvMessageDelta 只发一条 message_delta。
	ic, ok := codec.Inbound("anthropic")
	if !ok {
		t.Fatal("anthropic inbound missing")
	}
	se := ic.NewStreamEncoder(&ir.Request{Model: "claude-sonnet-4-6"})
	inEvents := []ir.Event{
		{Type: ir.EvMessageStart, MessageID: "msg_enc_1", Model: "claude-sonnet-4-6"},
		{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockText}},
		{Type: ir.EvTextDelta, Index: 0, Text: "hi"},
		{Type: ir.EvBlockStop, Index: 0},
		{Type: ir.EvMessageDelta, StopReason: ir.StopToolUse, Usage: &ir.Usage{InputTokens: 10, OutputTokens: 5}},
		{Type: ir.EvMessageDelta, StopReason: ir.StopEndTurn, Usage: &ir.Usage{InputTokens: 10, OutputTokens: 6}},
		{Type: ir.EvMessageStop},
	}
	var sb strings.Builder
	for _, ev := range inEvents {
		bs, err := se.Encode(ev)
		if err != nil {
			t.Fatalf("encoder Encode: %v", err)
		}
		for _, b := range bs {
			sb.Write(b)
		}
	}
	for _, b := range se.Finish() {
		sb.Write(b)
	}
	sse := sb.String()
	if c := strings.Count(sse, "event: message_delta\n"); c != 1 {
		t.Fatalf("expected 1 message_delta frame, got %d:\n%s", c, sse)
	}
	if !strings.Contains(sse, `"stop_reason":"tool_use"`) {
		t.Fatalf("expected stop_reason tool_use, got:\n%s", sse)
	}
	for _, line := range strings.Split(sse, "\n") {
		if strings.HasPrefix(line, "data: ") {
			var m map[string]any
			if err := json.Unmarshal([]byte(line[6:]), &m); err != nil {
				t.Fatalf("bad json line %q: %v", line, err)
			}
		}
	}
}
