package codec_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r236zADecodeWire(t *testing.T, upstream string, wire string) []ir.Event {
	t.Helper()
	oc, ok := codec.Outbound(upstream)
	if !ok {
		t.Fatalf("unknown outbound %q", upstream)
	}
	dec := oc.NewStreamDecoder()
	sc := codec.NewFrameScanner(strings.NewReader(wire))
	var out []ir.Event
	for sc.Scan() {
		f := sc.Frame()
		evs, err := dec.Feed(f.Event, f.Data)
		if err != nil {
			t.Fatalf("Feed(%q) returned error: %v", f.Event, err)
		}
		out = append(out, evs...)
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("FrameScanner error: %v", err)
	}
	return append(out, dec.Finish()...)
}

func r236zASummarize(evs []ir.Event) (text string, sawStop bool, errKinds []string) {
	for _, e := range evs {
		if e.Type == ir.EvTextDelta {
			text += e.Text
		}
		if e.Type == ir.EvMessageStop {
			sawStop = true
		}
		if e.Type == ir.EvError && e.Err != nil {
			errKinds = append(errKinds, string(e.Err.Kind))
		}
	}
	return
}

func TestR236ZAAnthropicDefaultMessageEventType(t *testing.T) {
	payloads := []string{
		`{"type":"message_start","message":{"id":"msg_01R236ZTest","type":"message","role":"assistant","content":[],"model":"claude-sonnet-4-5","usage":{"input_tokens":7,"output_tokens":1}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello "}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"world"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}}`,
		`{"type":"message_stop"}`,
	}
	var b strings.Builder
	b.WriteString(": relay heartbeat\r\n\r\n")
	for _, p := range payloads {
		// SSE 规范默认事件类型：显式 event: message 与省略 event 行等价。
		b.WriteString("event: message\r\ndata: ")
		b.WriteString(p)
		b.WriteString("\r\n\r\n")
	}
	text, sawStop, errKinds := r236zASummarize(r236zADecodeWire(t, "anthropic", b.String()))
	if text != "Hello world" || !sawStop || len(errKinds) != 0 {
		t.Fatalf("anthropic event: message stream lost payload: text=%q sawStop=%v errKinds=%v", text, sawStop, errKinds)
	}
}

func TestR236ZAResponsesDefaultMessageEventType(t *testing.T) {
	payloads := []string{
		`{"type":"response.created","sequence_number":0,"response":{"id":"resp_01R236Z","object":"response","created_at":1700000000,"status":"in_progress","model":"gpt-4o","output":[]}}`,
		`{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"message","id":"msg_01R236Z","status":"in_progress","role":"assistant","content":[]}}`,
		`{"type":"response.content_part.added","sequence_number":2,"item_id":"msg_01R236Z","output_index":0,"content_index":0,"part":{"type":"output_text","text":"","annotations":[]}}`,
		`{"type":"response.output_text.delta","sequence_number":3,"item_id":"msg_01R236Z","output_index":0,"content_index":0,"delta":"Hello "}`,
		`{"type":"response.output_text.delta","sequence_number":4,"item_id":"msg_01R236Z","output_index":0,"content_index":0,"delta":"world"}`,
		`{"type":"response.output_text.done","sequence_number":5,"item_id":"msg_01R236Z","output_index":0,"content_index":0,"text":"Hello world"}`,
		`{"type":"response.completed","sequence_number":6,"response":{"id":"resp_01R236Z","object":"response","created_at":1700000000,"status":"completed","model":"gpt-4o","output":[{"type":"message","id":"msg_01R236Z","status":"completed","role":"assistant","content":[{"type":"output_text","text":"Hello world","annotations":[]}]}],"usage":{"input_tokens":7,"output_tokens":4,"total_tokens":11}}}`,
	}
	var b strings.Builder
	for _, p := range payloads {
		b.WriteString("event: message\n")
		b.WriteString("data: ")
		b.WriteString(p)
		b.WriteString("\n\n")
	}
	text, sawStop, errKinds := r236zASummarize(r236zADecodeWire(t, "responses", b.String()))
	if text != "Hello world" || !sawStop || len(errKinds) != 0 {
		t.Fatalf("responses event: message stream lost payload: text=%q sawStop=%v errKinds=%v", text, sawStop, errKinds)
	}
}

func TestR236ZAExplicitEventNamesControl(t *testing.T) {
	anthWire := "event: ping\ndata: {\"type\":\"ping\"}\n\n" +
		"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_ctrl\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[],\"model\":\"claude-sonnet-4-5\",\"usage\":{\"input_tokens\":2,\"output_tokens\":1}}}\n\n" +
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"control ok\"}}\n\n" +
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\n" +
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
	text, sawStop, errKinds := r236zASummarize(r236zADecodeWire(t, "anthropic", anthWire))
	if text != "control ok" || !sawStop || len(errKinds) != 0 {
		t.Fatalf("explicit anthropic events broken: text=%q sawStop=%v errKinds=%v", text, sawStop, errKinds)
	}

	respWire := "event: response.created\ndata: {\"type\":\"response.created\",\"sequence_number\":0,\"response\":{\"id\":\"resp_ctrl\",\"object\":\"response\",\"created_at\":1700000000,\"status\":\"in_progress\",\"model\":\"gpt-4o\",\"output\":[]}}\n\n" +
		"event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"sequence_number\":1,\"output_index\":0,\"item\":{\"type\":\"message\",\"id\":\"msg_ctrl_r\",\"status\":\"in_progress\",\"role\":\"assistant\",\"content\":[]}}\n\n" +
		"event: response.content_part.added\ndata: {\"type\":\"response.content_part.added\",\"sequence_number\":2,\"item_id\":\"msg_ctrl_r\",\"output_index\":0,\"content_index\":0,\"part\":{\"type\":\"output_text\",\"text\":\"\",\"annotations\":[]}}\n\n" +
		"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"sequence_number\":3,\"item_id\":\"msg_ctrl_r\",\"output_index\":0,\"content_index\":0,\"delta\":\"ctrl\"}\n\n" +
		"event: response.completed\ndata: {\"type\":\"response.completed\",\"sequence_number\":4,\"response\":{\"id\":\"resp_ctrl\",\"object\":\"response\",\"created_at\":1700000000,\"status\":\"completed\",\"model\":\"gpt-4o\",\"output\":[{\"type\":\"message\",\"id\":\"msg_ctrl_r\",\"status\":\"completed\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"ctrl\",\"annotations\":[]}]}],\"usage\":{\"input_tokens\":3,\"output_tokens\":1,\"total_tokens\":4}}}\n\n"
	text, sawStop, errKinds = r236zASummarize(r236zADecodeWire(t, "responses", respWire))
	if text != "ctrl" || !sawStop || len(errKinds) != 0 {
		t.Fatalf("explicit responses events broken: text=%q sawStop=%v errKinds=%v", text, sawStop, errKinds)
	}
}
