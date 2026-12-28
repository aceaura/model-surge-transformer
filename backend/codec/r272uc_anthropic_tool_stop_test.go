package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r272ucRunAnthStream(t *testing.T, sse string) ([]ir.Event, error) {
	t.Helper()
	oc, _ := codec.Outbound("anthropic")
	dec := oc.NewStreamDecoder()
	sc := codec.NewFrameScanner(strings.NewReader(sse))
	var out []ir.Event
	for sc.Scan() {
		f := sc.Frame()
		evs, err := dec.Feed(f.Event, f.Data)
		if err != nil {
			return out, err
		}
		out = append(out, evs...)
	}
	tail := dec.Finish()
	out = append(out, tail...)
	return out, nil
}

func r272ucTerminalDeltaStop(evs []ir.Event) ir.StopReason {
	var sr ir.StopReason
	for _, ev := range evs {
		if ev.Type == ir.EvMessageDelta && ev.StopReason != "" {
			sr = ev.StopReason
		}
	}
	return sr
}

func r272ucAnthToolEndTurnSSE() string {
	frames := []string{
		`{"type":"message_start","message":{"id":"msg_Wx9kLm2pQ7","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[],"stop_reason":null,"usage":{"input_tokens":12,"output_tokens":1}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_01WxYzAbCd","name":"get_weather","input":{}}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"city\":"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"\"San Francisco\"}"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":24}}`,
		`{"type":"message_stop"}`,
	}
	var b strings.Builder
	for _, f := range frames {
		var m map[string]any
		_ = json.Unmarshal([]byte(f), &m)
		b.WriteString("event: ")
		b.WriteString(m["type"].(string))
		b.WriteString("\n")
		b.WriteString("data: ")
		b.WriteString(f)
		b.WriteString("\n\n")
	}
	return b.String()
}

func TestR272UCAnthropicStreamEndTurnToolStopEventAndChatBridge(t *testing.T) {
	sse := r272ucAnthToolEndTurnSSE()
	evs, err := r272ucRunAnthStream(t, sse)
	if err != nil {
		t.Fatalf("anthropic stream decode: %v", err)
	}
	if sr := r272ucTerminalDeltaStop(evs); sr != ir.StopToolUse {
		t.Fatalf("EvMessageDelta stop reason = %q, want %q for complete client tool_use + end_turn", sr, ir.StopToolUse)
	}

	// 直接桥接到 Chat 流：客户端必须在 finish_reason 看到 tool_calls 才会执行工具。
	ic, _ := codec.Inbound("chat_completions")
	enc := ic.NewStreamEncoder(&ir.Request{Model: "gpt-4o", Stream: true})
	var chatSSE strings.Builder
	for _, ev := range evs {
		bs, err := enc.Encode(ev)
		if err != nil {
			t.Fatalf("chat stream encode: %v", err)
		}
		for _, b := range bs {
			chatSSE.Write(b)
			chatSSE.WriteByte('\n')
		}
	}
	for _, fr := range enc.Finish() {
		chatSSE.Write(fr)
		chatSSE.WriteByte('\n')
	}
	if !strings.Contains(chatSSE.String(), `"finish_reason":"tool_calls"`) {
		t.Fatalf("chat bridged stream finish_reason not tool_calls:\n%s", chatSSE.String())
	}
}

func TestR272UCAnthropicStreamEndTurnToolAnthropicBridgeAndEOF(t *testing.T) {
	// 省略 message_stop、以 EOF 结束：非流式与聚合契约仍应把 end_turn 升格为 tool_use。
	sse := r272ucAnthToolEndTurnSSE()
	sse = sse[:strings.LastIndex(sse, "event: message_stop")]
	evs, err := r272ucRunAnthStream(t, sse)
	if err != nil {
		t.Fatalf("anthropic stream decode without message_stop: %v", err)
	}

	ic, _ := codec.Inbound("anthropic")
	enc := ic.NewStreamEncoder(&ir.Request{Model: "claude-sonnet-4-5", Stream: true})
	var outSSE strings.Builder
	for _, ev := range evs {
		bs, err := enc.Encode(ev)
		if err != nil {
			t.Fatalf("anthropic re-encode: %v", err)
		}
		for _, b := range bs {
			outSSE.Write(b)
			outSSE.WriteByte('\n')
		}
	}
	for _, fr := range enc.Finish() {
		outSSE.Write(fr)
		outSSE.WriteByte('\n')
	}

	found := false
	for _, line := range strings.Split(outSSE.String(), "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &m); err != nil {
			continue
		}
		if m["type"] == "message_delta" {
			if d, ok := m["delta"].(map[string]any); ok && d["stop_reason"] != nil {
				found = true
				if d["stop_reason"] != "tool_use" {
					t.Fatalf("bridged anthropic message_delta stop_reason = %v, want tool_use", d["stop_reason"])
				}
			}
		}
	}
	if !found {
		t.Fatalf("no message_delta stop_reason emitted: %s", outSSE.String())
	}
}

func TestR272UCAnthropicStreamStopPromotionControls(t *testing.T) {
	base := r272ucAnthToolEndTurnSSE()
	// max_tokens 截断即便参数完整也不得升格。
	trunc := strings.Replace(base, `"stop_reason":"end_turn"`, `"stop_reason":"max_tokens"`, 1)
	evs, err := r272ucRunAnthStream(t, trunc)
	if err != nil {
		t.Fatalf("max_tokens decode: %v", err)
	}
	if sr := r272ucTerminalDeltaStop(evs); sr != ir.StopMaxTokens {
		t.Fatalf("max_tokens promoted unexpectedly: %q", sr)
	}

	// 半截 JSON 参数不完整，end_turn 不能升格。
	broken := strings.Replace(base, `\"San Francisco\"}`, ``, 1)
	evs, err = r272ucRunAnthStream(t, broken)
	if err != nil {
		t.Fatalf("broken args decode: %v", err)
	}
	if sr := r272ucTerminalDeltaStop(evs); sr != ir.StopEndTurn {
		t.Fatalf("broken tool args promoted unexpectedly: %q", sr)
	}
}
