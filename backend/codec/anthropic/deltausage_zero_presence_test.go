package anthropic

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r172RunBridge(t *testing.T, raw string) (string, ir.TerminalInfo) {
	t.Helper()
	dec := newStreamDecoder()
	enc := newStreamEncoder()
	var out strings.Builder
	scanner := codec.NewFrameScanner(strings.NewReader(raw))
	for scanner.Scan() {
		f := scanner.Frame()
		evs, err := dec.Feed(f.Event, f.Data)
		if err != nil {
			t.Fatalf("Feed: %v", err)
		}
		for _, ev := range evs {
			frames, err := enc.Encode(ev)
			if err != nil {
				t.Fatalf("Encode(%v): %v", ev.Type, err)
			}
			for _, fr := range frames {
				out.Write(fr)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan: %v", err)
	}
	for _, ev := range dec.Finish() {
		frames, err := enc.Encode(ev)
		if err != nil {
			t.Fatalf("Encode finish: %v", err)
		}
		for _, fr := range frames {
			out.Write(fr)
		}
	}
	for _, fr := range enc.Finish() {
		out.Write(fr)
	}
	return out.String(), dec.TerminalInfo()
}

func r172DeltaUsage(t *testing.T, wire string) map[string]any {
	t.Helper()
	body := frameBody(t, wire, "message_delta")
	dataIdx := strings.Index(body, "data:")
	if dataIdx < 0 {
		t.Fatalf("no data line: %s", body)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(body[dataIdx+5:])), &m); err != nil {
		t.Fatalf("unmarshal delta: %v (%s)", err, body)
	}
	u, _ := m["usage"].(map[string]any)
	if u == nil {
		t.Fatalf("delta missing usage: %v", m)
	}
	return u
}

const r172ExplicitZeroSSE = `event: message_start
data: {"type":"message_start","message":{"id":"msg_z","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[],"usage":{"input_tokens":100,"cache_creation_input_tokens":20,"cache_read_input_tokens":50,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"input_tokens":0,"cache_read_input_tokens":0,"output_tokens":42}}

event: message_stop
data: {"type":"message_stop"}

`

const r172OmittedPromptSSE = `event: message_start
data: {"type":"message_start","message":{"id":"msg_o","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[],"usage":{"input_tokens":100,"cache_creation_input_tokens":20,"cache_read_input_tokens":50}}}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":42}}

event: message_stop
data: {"type":"message_stop"}

`

const r172ShrinkingSSE = `event: message_start
data: {"type":"message_start","message":{"id":"msg_s","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[],"usage":{"input_tokens":100,"cache_read_input_tokens":50}}}

event: message_delta
data: {"type":"message_delta","delta":{},"usage":{"input_tokens":100,"cache_read_input_tokens":50,"output_tokens":10}}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":40,"cache_read_input_tokens":10,"output_tokens":42}}

event: message_stop
data: {"type":"message_stop"}

`

func TestR172DeltaExplicitZeroPromptReachesAnthropicWire(t *testing.T) {
	wire, _ := r172RunBridge(t, r172ExplicitZeroSSE)
	u := r172DeltaUsage(t, wire)
	if v, ok := u["input_tokens"]; !ok || v != float64(0) {
		t.Errorf("explicit input_tokens:0 lost on outbound message_delta: %v (ok=%v)", v, ok)
	}
	if v, ok := u["cache_read_input_tokens"]; !ok || v != float64(0) {
		t.Errorf("explicit cache_read_input_tokens:0 lost on outbound message_delta: %v (ok=%v)", v, ok)
	}
	if v, ok := u["cache_creation_input_tokens"]; ok {
		t.Errorf("omitted cache_creation_input_tokens must not be synthesized on delta: %v", v)
	}
	if u["output_tokens"] != float64(42) {
		t.Errorf("output_tokens = %v, want 42", u["output_tokens"])
	}
}

func TestR172DeltaOmittedPromptStaysOmittedAndTerminalKeepsStart(t *testing.T) {
	wire, ti := r172RunBridge(t, r172OmittedPromptSSE)
	u := r172DeltaUsage(t, wire)
	for _, k := range []string{"input_tokens", "cache_read_input_tokens", "cache_creation_input_tokens"} {
		if v, ok := u[k]; ok {
			t.Errorf("%s omitted by delta but emitted on outbound message_delta: %v", k, v)
		}
	}
	if u["output_tokens"] != float64(42) {
		t.Errorf("output_tokens = %v, want 42", u["output_tokens"])
	}
	if ti.Usage == nil {
		t.Fatal("TerminalInfo().Usage is nil")
	}
	if ti.Usage.InputTokens != 100 || ti.Usage.CacheReadTokens != 50 || ti.Usage.CacheWriteTokens != 20 || ti.Usage.OutputTokens != 42 {
		t.Errorf("TerminalInfo().Usage = %+v, want input=100 cacheRead=50 cacheWrite=20 output=42", *ti.Usage)
	}
}

func TestR172DeltaShrinkingPromptCountersOverwriteMidStreamMax(t *testing.T) {
	wire, ti := r172RunBridge(t, r172ShrinkingSSE)
	u := r172DeltaUsage(t, wire)
	if u["input_tokens"] != float64(40) || u["cache_read_input_tokens"] != float64(10) || u["output_tokens"] != float64(42) {
		t.Errorf("terminal message_delta usage = %v, want input=40 cache_read=10 output=42", u)
	}
	if ti.Usage == nil || ti.Usage.InputTokens != 40 || ti.Usage.CacheReadTokens != 10 || ti.Usage.OutputTokens != 42 {
		t.Errorf("TerminalInfo().Usage = %+v, want input=40 cacheRead=10 output=42", ti.Usage)
	}
}

func TestR172DeltaPromptUsageRoundTripPreservesEvents(t *testing.T) {
	for _, raw := range []string{r172ExplicitZeroSSE, r172OmittedPromptSSE, r172ShrinkingSSE, fullStream} {
		first := feed(t, raw)
		enc := newStreamEncoder()
		var wire strings.Builder
		for _, e := range first {
			frames, err := enc.Encode(e)
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			for _, f := range frames {
				wire.Write(f)
			}
		}
		for _, f := range enc.Finish() {
			wire.Write(f)
		}
		second := feed(t, wire.String())
		if !reflect.DeepEqual(first, second) {
			t.Errorf("stream round trip drifted:\n first = %+v\nsecond = %+v", first, second)
		}
	}
}
