package anthropic

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func feedClosedWire(t *testing.T, d *streamDecoder, frames ...string) []ir.Event {
	t.Helper()
	var evs []ir.Event
	for _, f := range frames {
		got, err := d.Feed("", f)
		if err != nil {
			t.Fatalf("Feed(%s): %v", f, err)
		}
		evs = append(evs, got...)
	}
	return evs
}

func TestClosedWireSuppressesLateDeltaAndDuplicateStop(t *testing.T) {
	d := newStreamDecoder()
	evs := feedClosedWire(t, d,
		`{"type":"message_start","message":{"id":"m1","type":"message","role":"assistant","model":"m","content":[],"usage":{"input_tokens":1,"output_tokens":1}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_1","name":"get_weather","input":{}}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"city\":\"Paris\"}"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"city\":\"Paris\"}"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":5}}`,
		`{"type":"message_stop"}`,
	)
	starts, stops, inputs := 0, 0, ""
	for _, e := range evs {
		switch e.Type {
		case ir.EvBlockStart:
			starts++
		case ir.EvBlockStop:
			stops++
		case ir.EvToolInput:
			inputs += e.Text
		}
	}
	if starts != 1 || stops != 1 || inputs != `{"city":"Paris"}` {
		t.Fatalf("closed wire leaked events: starts=%d stops=%d inputs=%q", starts, stops, inputs)
	}

	// message_delta 后迟到已闭合文本 delta 不重开；同一 wire index 新 start 复用不受影响。
	d2 := newStreamDecoder()
	evs2 := feedClosedWire(t, d2,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"LATE"}}`,
	)
	lastType := evs2[len(evs2)-1].Type
	text := ""
	for _, e := range evs2 {
		if e.Type == ir.EvTextDelta {
			text += e.Text
		}
	}
	if lastType != ir.EvMessageDelta || strings.Contains(text, "LATE") {
		t.Fatalf("late text delta after close leaked: last=%v text=%q", lastType, text)
	}

	// wire index 复用正常开新块；从未 stop 的裸 delta 兼容保留。
	d3 := newStreamDecoder()
	evs3 := feedClosedWire(t, d3,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`,
	)
	d4 := newStreamDecoder()
	evs4 := feedClosedWire(t, d4, `{"type":"content_block_delta","index":3,"delta":{"type":"text_delta","text":"bare"}}`)
	if len(evs3) < 4 || evs4[0].Type != ir.EvTextDelta || evs4[0].Index != 3 {
		t.Fatalf("reuse or bare delta broken: evs3=%v evs4=%v", evs3, evs4)
	}
}
