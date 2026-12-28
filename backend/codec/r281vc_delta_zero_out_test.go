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

func r281vcDecodeStream(t *testing.T, frames [][2]string) ([]ir.Event, ir.TerminalInfo) {
	t.Helper()
	uc, _ := codec.Outbound(codec.ProtocolAnthropic)
	dec := uc.NewStreamDecoder()
	var evs []ir.Event
	for _, f := range frames {
		out, err := dec.Feed(f[0], f[1])
		if err != nil {
			t.Fatalf("Feed %s: %v", f[0], err)
		}
		evs = append(evs, out...)
	}
	evs = append(evs, dec.Finish()...)
	var ti ir.TerminalInfo
	if p, ok := dec.(interface{ TerminalInfo() ir.TerminalInfo }); ok {
		ti = p.TerminalInfo()
	}
	return evs, ti
}

func r281vcChatCompletionTokens(t *testing.T, evs []ir.Event) int64 {
	t.Helper()
	ic, _ := codec.Inbound(codec.ProtocolChatCompletions)
	enc := ic.NewStreamEncoder(&ir.Request{Stream: true})
	var sb strings.Builder
	for _, ev := range evs {
		out, err := enc.Encode(ev)
		if err != nil {
			t.Fatalf("stream Encode(%v): %v", ev.Type, err)
		}
		for _, b := range out {
			sb.Write(b)
		}
	}
	for _, b := range enc.Finish() {
		sb.Write(b)
	}
	scanner := codec.NewFrameScanner(strings.NewReader(sb.String()))
	var last *int64
	for scanner.Scan() {
		data := strings.TrimSpace(scanner.Frame().Data)
		if data == "" || data == "[DONE]" {
			continue
		}
		var chunk struct {
			Usage *struct {
				CompletionTokens *int64 `json:"completion_tokens"`
			} `json:"usage"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			t.Fatalf("chat chunk unmarshal: %v (%s)", err, data)
		}
		if chunk.Usage != nil && chunk.Usage.CompletionTokens != nil {
			v := *chunk.Usage.CompletionTokens
			last = &v
		}
	}
	if last == nil {
		t.Fatalf("no usage chunk emitted on chat stream")
	}
	return *last
}

func r281vcAggregate(evs []ir.Event) ir.Usage {
	agg := &ir.Aggregator{}
	for _, ev := range evs {
		agg.Add(ev)
	}
	return agg.Response().Usage
}

func r281vcMsgStart() [2]string {
	return [2]string{"message_start", `{"type":"message_start","message":{"id":"msg_r281vc","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[],"usage":{"input_tokens":100,"cache_read_input_tokens":40,"output_tokens":1}}}`}
}

// message_delta 的 usage.output_tokens 是累计值：终帧显式给出 0 时即使前序进度帧报过
// 非零值也必须覆盖为 0，与 TerminalInfo、非流式 DecodeResponse 及官方 SDK 聚合一致。
func TestR281VCAnthropicDeltaZeroOutputOverwritesProgress(t *testing.T) {
	evs, ti := r281vcDecodeStream(t, [][2]string{
		r281vcMsgStart(),
		{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`},
		{"content_block_stop", `{"type":"content_block_stop","index":0}`},
		{"message_delta", `{"type":"message_delta","delta":{},"usage":{"output_tokens":15}}`},
		{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":0}}`},
		{"message_stop", `{"type":"message_stop"}`},
	})
	aggU := r281vcAggregate(evs)
	uc, _ := codec.Outbound(codec.ProtocolAnthropic)
	respNS, err := uc.DecodeResponse([]byte(`{"id":"msg_r281vc","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":100,"cache_read_input_tokens":40,"output_tokens":0}}`))
	if err != nil {
		t.Fatalf("non-stream DecodeResponse: %v", err)
	}
	if aggU.OutputTokens != 0 {
		t.Errorf("aggregated OutputTokens = %d, want explicit terminal 0 (non-stream=%d, TerminalInfo=%d)", aggU.OutputTokens, respNS.Usage.OutputTokens, ti.Usage.OutputTokens)
	}
	if got := r281vcChatCompletionTokens(t, evs); got != 0 {
		t.Errorf("chat stream completion_tokens = %d, want explicit terminal 0", got)
	}
}

// 正向对照：常规终帧非零 output_tokens、末帧省略 output_tokens 沿用前值、非流式正数计数均不变。
func TestR281VCAnthropicDeltaUsageControls(t *testing.T) {
	normal, _ := r281vcDecodeStream(t, [][2]string{
		r281vcMsgStart(),
		{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`},
		{"content_block_stop", `{"type":"content_block_stop","index":0}`},
		{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":25}}`},
		{"message_stop", `{"type":"message_stop"}`},
	})
	if u := r281vcAggregate(normal); u.OutputTokens != 25 || u.InputTokens != 100 || u.CacheReadTokens != 40 {
		t.Errorf("normal usage = %+v, want out=25 in=100 cr=40", u)
	}
	if got := r281vcChatCompletionTokens(t, normal); got != 25 {
		t.Errorf("normal chat completion_tokens = %d, want 25", got)
	}

	omitTail, _ := r281vcDecodeStream(t, [][2]string{
		r281vcMsgStart(),
		{"message_delta", `{"type":"message_delta","delta":{},"usage":{"input_tokens":120,"output_tokens":30}}`},
		{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":120}}`},
		{"message_stop", `{"type":"message_stop"}`},
	})
	if u := r281vcAggregate(omitTail); u.OutputTokens != 30 {
		t.Errorf("omitted output_tokens on tail should keep 30, got %d", u.OutputTokens)
	}

	uc, _ := codec.Outbound(codec.ProtocolAnthropic)
	nsPos, err := uc.DecodeResponse([]byte(`{"id":"msg_ns","type":"message","role":"assistant","model":"claude","content":[],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":42}}`))
	if err != nil || nsPos.Usage.OutputTokens != 42 {
		t.Errorf("non-stream positive output_tokens = %+v err=%v, want 42", nsPos.Usage, err)
	}
}
