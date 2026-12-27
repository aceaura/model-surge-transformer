package anthropic_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func feedAnthStream(t *testing.T, frames [][2]string) ([]ir.Event, codec.StreamDecoder) {
	t.Helper()
	oc, ok := codec.Outbound(codec.ProtocolAnthropic)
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

func TestR58MessageStopWithoutDeltaInfersToolUseAndSuppressesPostStop(t *testing.T) {
	frames := [][2]string{
		{"message_start", `{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","content":[],"model":"claude-sonnet-4-6","stop_reason":null,"usage":{"input_tokens":10,"output_tokens":1}}}`},
		{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_1","name":"get_weather","input":{}}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"city\":\"SH\"}"}}`},
		{"content_block_stop", `{"type":"content_block_stop","index":0}`},
		{"message_stop", `{"type":"message_stop"}`},
	}
	all, sd := feedAnthStream(t, append(append([][2]string{}, frames...),
		[2]string{"content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"POLLUTED"}}`},
		[2]string{"error", `{"type":"error","error":{"type":"overloaded_error","message":"late"}}`},
	))

	deltaIdx, stopIdx := -1, -1
	for i, ev := range all {
		switch ev.Type {
		case ir.EvMessageDelta:
			if deltaIdx == -1 {
				deltaIdx = i
			}
			if ev.StopReason != ir.StopToolUse {
				t.Fatalf("inferred EvMessageDelta stop = %q, want tool_use", ev.StopReason)
			}
		case ir.EvMessageStop:
			stopIdx = i
		case ir.EvTextDelta:
			if strings.Contains(ev.Text, "POLLUTED") {
				t.Fatalf("post-stop text leaked: %+v", ev)
			}
		case ir.EvError:
			t.Fatalf("post-stop error leaked: %+v", ev)
		}
	}
	if deltaIdx == -1 || stopIdx == -1 || deltaIdx > stopIdx {
		t.Fatalf("expected EvMessageDelta before EvMessageStop, got deltaIdx=%d stopIdx=%d events=%+v", deltaIdx, stopIdx, all)
	}
	ti, ok := sd.(interface{ TerminalInfo() ir.TerminalInfo })
	if !ok {
		t.Fatal("decoder missing TerminalInfo")
	}
	info := ti.TerminalInfo()
	if info.StopReason != ir.StopToolUse || info.State != ir.TerminalCompleted {
		t.Fatalf("TerminalInfo = %+v, want tool_use/completed", info)
	}
	if sn, ok := sd.(codec.StreamNotes); ok {
		found := false
		for _, n := range sn.Notes() {
			if strings.HasPrefix(n, "filled in stop_reason before message_stop") {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing filled in stop_reason note: %v", sn.Notes())
		}
	}

	// 跨协议出站编码验证：Chat 拿到 finish_reason=tool_calls，Anthropic 拿到 stop_reason=tool_use。
	for _, target := range []string{codec.ProtocolAnthropic, codec.ProtocolChatCompletions, codec.ProtocolResponses} {
		ic, ok := codec.Inbound(target)
		if !ok {
			t.Fatalf("%s inbound missing", target)
		}
		enc := ic.NewStreamEncoder(&ir.Request{Model: "claude-sonnet-4-6"})
		var sb strings.Builder
		clean, _ := feedAnthStream(t, frames)
		for _, ev := range clean {
			framesOut, err := enc.Encode(ev)
			if err != nil {
				t.Fatal(err)
			}
			for _, b := range framesOut {
				sb.Write(b)
			}
		}
		for _, b := range enc.Finish() {
			sb.Write(b)
		}
		out := sb.String()
		switch target {
		case codec.ProtocolChatCompletions:
			if !strings.Contains(out, `"finish_reason":"tool_calls"`) {
				t.Fatalf("chat stream missing finish_reason=tool_calls:\n%s", out)
			}
		case codec.ProtocolAnthropic:
			if !strings.Contains(out, `"stop_reason":"tool_use"`) {
				t.Fatalf("anthropic stream missing stop_reason=tool_use:\n%s", out)
			}
		}
	}
}

func TestR58MessageStopWithoutToolInfersEndTurnAndExplicitDeltaKept(t *testing.T) {
	frames := [][2]string{
		{"message_start", `{"type":"message_start","message":{"id":"msg_2","type":"message","role":"assistant","content":[],"model":"claude-sonnet-4-6","usage":{"input_tokens":5,"output_tokens":1}}}`},
		{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hi"}}`},
		{"content_block_stop", `{"type":"content_block_stop","index":0}`},
		{"message_stop", `{"type":"message_stop"}`},
	}
	all, _ := feedAnthStream(t, frames)
	sawDelta := false
	for _, ev := range all {
		if ev.Type == ir.EvMessageDelta {
			sawDelta = true
			if ev.StopReason != ir.StopEndTurn {
				t.Fatalf("stop = %q, want end_turn", ev.StopReason)
			}
		}
	}
	if !sawDelta {
		t.Fatalf("no EvMessageDelta synthesized: %+v", all)
	}

	all2, _ := feedAnthStream(t, [][2]string{
		frames[0], frames[1], frames[2], frames[3],
		{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"max_tokens"},"usage":{"output_tokens":128}}`},
		{"message_stop", `{"type":"message_stop"}`},
	})
	deltaCount := 0
	for _, ev := range all2 {
		if ev.Type == ir.EvMessageDelta {
			deltaCount++
			if ev.StopReason != ir.StopMaxTokens {
				t.Fatalf("explicit stop reason overwritten: %q", ev.StopReason)
			}
		}
	}
	if deltaCount != 1 {
		t.Fatalf("expected exactly 1 EvMessageDelta, got %d", deltaCount)
	}
}

func TestR58AnthropicStreamEncoderDropsEventsAfterMessageStop(t *testing.T) {
	ic, _ := codec.Inbound(codec.ProtocolAnthropic)
	enc := ic.NewStreamEncoder(&ir.Request{Model: "claude-sonnet-4-6"})
	for _, ev := range []ir.Event{
		{Type: ir.EvMessageStart, MessageID: "msg_1", Model: "claude-sonnet-4-6"},
		{Type: ir.EvMessageDelta, StopReason: ir.StopEndTurn},
		{Type: ir.EvMessageStop},
	} {
		if _, err := enc.Encode(ev); err != nil {
			t.Fatal(err)
		}
	}
	for _, ev := range []ir.Event{
		{Type: ir.EvTextDelta, Index: 0, Text: "POLLUTED"},
		{Type: ir.EvError, Err: ir.NewError(ir.ErrUpstream, 500, "x", "late")},
	} {
		frames, err := enc.Encode(ev)
		if err != nil {
			t.Fatal(err)
		}
		if len(frames) != 0 {
			t.Fatalf("encoder emitted frames after message_stop: %q", frames)
		}
	}
	if got := enc.Finish(); len(got) != 0 {
		t.Fatalf("Finish after message_stop emitted: %q", got)
	}
}
