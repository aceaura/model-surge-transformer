// Placement: backend/codec/gemini/r299wa_tool_order_test.go (package gemini_test)
// Run: go test ./codec/gemini -run TestR299WA -count=1 -v
package gemini_test

import (
	"encoding/json"
	"strings"
	"testing"

	transformer "github.com/aceaura/model-surge-transformer/backend"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

const r299waAnthParallelSSE = `event: message_start
data: {"type":"message_start","message":{"id":"msg_WA","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[],"stop_reason":null,"usage":{"input_tokens":20,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_01WxYzAbCd","name":"alpha","input":{}}}

event: content_block_start
data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_02AbCdEfGh","name":"beta","input":{}}}

event: content_block_delta
data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"y\":2}"}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"x\":1}"}}

event: content_block_stop
data: {"type":"content_block_stop","index":1}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":25}}

event: message_stop
data: {"type":"message_stop"}
`

const r299waRespParallelSSE = `event: response.created
data: {"type":"response.created","response":{"id":"resp_WA","object":"response","created_at":1700000000,"model":"gpt-4o","status":"in_progress","output":[],"parallel_tool_calls":true}}

event: response.output_item.added
data: {"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_WA1","call_id":"callWx9kLm2pQ7","name":"alpha","arguments":""}}

event: response.output_item.added
data: {"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","id":"fc_WA2","call_id":"callZx8Mn4BvC2","name":"beta","arguments":""}}

event: response.function_call_arguments.delta
data: {"type":"response.function_call_arguments.delta","item_id":"fc_WA1","output_index":0,"delta":"{\"x\":1}"}

event: response.function_call_arguments.delta
data: {"type":"response.function_call_arguments.delta","item_id":"fc_WA2","output_index":1,"delta":"{\"y\":2}"}

event: response.output_item.done
data: {"type":"response.output_item.done","output_index":1,"item":{"type":"function_call","id":"fc_WA2","call_id":"callZx8Mn4BvC2","name":"beta","arguments":"{\"y\":2}"}}

event: response.output_item.done
data: {"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_WA1","call_id":"callWx9kLm2pQ7","name":"alpha","arguments":"{\"x\":1}"}}

event: response.completed
data: {"type":"response.completed","response":{"id":"resp_WA","object":"response","created_at":1700000000,"model":"gpt-4o","status":"completed","output":[{"type":"function_call","id":"fc_WA1","call_id":"callWx9kLm2pQ7","name":"alpha","arguments":"{\"x\":1}"},{"type":"function_call","id":"fc_WA2","call_id":"callZx8Mn4BvC2","name":"beta","arguments":"{\"y\":2}"}],"usage":{"input_tokens":20,"output_tokens":25,"total_tokens":45}}}

`

type r299waCall struct {
	Name string
	ID   string
	Args map[string]any
}

func r299waFeedSSE(t *testing.T, b interface {
	Feed(string, string) ([][]byte, error)
}, sse string) [][]byte {
	t.Helper()
	var out [][]byte
	for _, chunk := range strings.Split(sse, "\n\n") {
		chunk = strings.TrimSpace(chunk)
		if chunk == "" || chunk == "data: [DONE]" {
			continue
		}
		evName, data := "", ""
		for _, ln := range strings.Split(chunk, "\n") {
			if strings.HasPrefix(ln, "event:") {
				evName = strings.TrimSpace(ln[6:])
			} else if strings.HasPrefix(ln, "data:") {
				data = strings.TrimSpace(ln[5:])
			}
		}
		if data == "" {
			continue
		}
		fr, err := b.Feed(evName, data)
		if err != nil {
			t.Fatalf("bridge Feed: %v", err)
		}
		out = append(out, fr...)
	}
	return out
}

func r299waExtractCalls(t *testing.T, frames [][]byte) []r299waCall {
	t.Helper()
	var calls []r299waCall
	for _, raw := range frames {
		s := strings.TrimSpace(string(raw))
		for _, line := range strings.Split(s, "\n") {
			if strings.HasPrefix(line, "data:") {
				s = strings.TrimSpace(line[5:])
			}
		}
		var w struct {
			Candidates []struct {
				Content *struct {
					Parts []struct {
						FunctionCall *struct {
							Name string         `json:"name"`
							ID   string         `json:"id"`
							Args map[string]any `json:"args"`
						} `json:"functionCall"`
					} `json:"parts"`
				} `json:"content"`
			} `json:"candidates"`
		}
		if err := json.Unmarshal([]byte(s), &w); err != nil {
			t.Fatalf("unmarshal gemini frame %q: %v", s, err)
		}
		for _, c := range w.Candidates {
			if c.Content == nil {
				continue
			}
			for _, p := range c.Content.Parts {
				if p.FunctionCall != nil {
					calls = append(calls, r299waCall{Name: p.FunctionCall.Name, ID: p.FunctionCall.ID, Args: p.FunctionCall.Args})
				}
			}
		}
	}
	return calls
}

func r299waAssertAlphaBeta(t *testing.T, calls []r299waCall) {
	t.Helper()
	if len(calls) != 2 {
		t.Fatalf("expected 2 functionCall parts, got %d (%+v)", len(calls), calls)
	}
	if calls[0].Name != "alpha" || calls[1].Name != "beta" {
		t.Fatalf("parallel functionCall order must follow block order [alpha beta], got [%s %s] (IDs %s, %s)", calls[0].Name, calls[1].Name, calls[0].ID, calls[1].ID)
	}
	if calls[0].Args["x"] != float64(1) || calls[1].Args["y"] != float64(2) {
		t.Fatalf("tool args mismatched with reordered calls: %+v", calls)
	}
}

func TestR299WABridgedAnthropicParallelToolOrder(t *testing.T) {
	tr, err := transformer.New()
	if err != nil {
		t.Fatal(err)
	}
	// in = client protocol (gemini), out = upstream protocol (anthropic)
	b, err := tr.NewBridge(codec.ProtocolGemini, codec.ProtocolAnthropic, &ir.Request{})
	if err != nil {
		t.Fatal(err)
	}
	frames := r299waFeedSSE(t, b, r299waAnthParallelSSE)
	frames = append(frames, b.Finish()...)
	r299waAssertAlphaBeta(t, r299waExtractCalls(t, frames))
}

func TestR299WABridgedResponsesParallelToolOrder(t *testing.T) {
	tr, err := transformer.New()
	if err != nil {
		t.Fatal(err)
	}
	b, err := tr.NewBridge(codec.ProtocolGemini, codec.ProtocolResponses, &ir.Request{})
	if err != nil {
		t.Fatal(err)
	}
	frames := r299waFeedSSE(t, b, r299waRespParallelSSE)
	frames = append(frames, b.Finish()...)
	r299waAssertAlphaBeta(t, r299waExtractCalls(t, frames))
}

func TestR299WAOutOfOrderIRBlockClose(t *testing.T) {
	ic, ok := codec.Inbound(codec.ProtocolGemini)
	if !ok {
		t.Fatal("missing gemini inbound codec")
	}
	enc := ic.NewStreamEncoder(&ir.Request{})
	var frames [][]byte
	feed := func(evs ...ir.Event) {
		for _, ev := range evs {
			out, err := enc.Encode(ev)
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			frames = append(frames, out...)
		}
	}
	feed(
		ir.Event{Type: ir.EvMessageStart, Model: "claude-sonnet-4-5"},
		ir.Event{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{Name: "alpha", ID: "toolu_01WxYzAbCd"}}},
		ir.Event{Type: ir.EvBlockStart, Index: 1, Block: &ir.Block{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{Name: "beta", ID: "toolu_02AbCdEfGh"}}},
		ir.Event{Type: ir.EvToolInput, Index: 0, Text: `{"x":1}`},
		ir.Event{Type: ir.EvToolInput, Index: 1, Text: `{"y":2}`},
		ir.Event{Type: ir.EvBlockStop, Index: 1},
		ir.Event{Type: ir.EvBlockStop, Index: 0},
		ir.Event{Type: ir.EvMessageDelta, StopReason: ir.StopToolUse},
		ir.Event{Type: ir.EvMessageStop},
	)
	frames = append(frames, enc.Finish()...)
	r299waAssertAlphaBeta(t, r299waExtractCalls(t, frames))
}

// Control 1: non-stream path on identical upstream stream already orders alpha then beta.
func TestR299WANonStreamParallelOrderControl(t *testing.T) {
	oc, ok := codec.Outbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("missing anthropic outbound codec")
	}
	dec := oc.NewStreamDecoder()
	agg := &ir.Aggregator{}
	for _, chunk := range strings.Split(r299waAnthParallelSSE, "\n\n") {
		chunk = strings.TrimSpace(chunk)
		if chunk == "" {
			continue
		}
		var evName, data string
		for _, ln := range strings.Split(chunk, "\n") {
			if strings.HasPrefix(ln, "event:") {
				evName = strings.TrimSpace(ln[6:])
			} else if strings.HasPrefix(ln, "data:") {
				data = strings.TrimSpace(ln[5:])
			}
		}
		evs, err := dec.Feed(evName, data)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range evs {
			agg.Add(e)
		}
	}
	for _, e := range dec.Finish() {
		agg.Add(e)
	}
	ic, _ := codec.Inbound(codec.ProtocolGemini)
	body, err := ic.EncodeResponse(agg.Response())
	if err != nil {
		t.Fatal(err)
	}
	calls := r299waExtractCalls(t, [][]byte{body})
	r299waAssertAlphaBeta(t, calls)
}

// Control 2: in-order sequential tool close must still flush immediately on EvBlockStop.
func TestR299WAInOrderToolCloseImmediateControl(t *testing.T) {
	ic, _ := codec.Inbound(codec.ProtocolGemini)
	enc := ic.NewStreamEncoder(&ir.Request{})
	must := func(ev ir.Event) [][]byte {
		out, err := enc.Encode(ev)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	must(ir.Event{Type: ir.EvMessageStart, Model: "claude-sonnet-4-5"})
	must(ir.Event{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{Name: "alpha", ID: "toolu_01WxYzAbCd"}}})
	must(ir.Event{Type: ir.EvToolInput, Index: 0, Text: `{"x":1}`})
	close0 := must(ir.Event{Type: ir.EvBlockStop, Index: 0})
	if got := r299waExtractCalls(t, close0); len(got) != 1 || got[0].Name != "alpha" {
		t.Fatalf("first sequential tool must flush at its own EvBlockStop, got %+v", got)
	}
	must(ir.Event{Type: ir.EvBlockStart, Index: 1, Block: &ir.Block{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{Name: "beta", ID: "toolu_02AbCdEfGh"}}})
	must(ir.Event{Type: ir.EvToolInput, Index: 1, Text: `{"y":2}`})
	close1 := must(ir.Event{Type: ir.EvBlockStop, Index: 1})
	if got := r299waExtractCalls(t, close1); len(got) != 1 || got[0].Name != "beta" {
		t.Fatalf("second sequential tool must flush at its own EvBlockStop, got %+v", got)
	}
	must(ir.Event{Type: ir.EvMessageDelta, StopReason: ir.StopToolUse})
	must(ir.Event{Type: ir.EvMessageStop})
	_ = enc.Finish()
}
