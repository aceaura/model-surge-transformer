// Target placement: backend/codec/r239q_candidate_b_test.go (package codec_test)
package codec_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/bridge"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r239qBDecodeAgg(t *testing.T, rawSSE string) (*ir.Response, int) {
	t.Helper()
	oc, ok := codec.Outbound("responses")
	if !ok {
		t.Fatal("responses outbound codec missing")
	}
	dec := oc.NewStreamDecoder()
	agg := &bridge.Aggregate{}
	argEvents := 0
	sc := codec.NewFrameScanner(strings.NewReader(rawSSE))
	for sc.Scan() {
		f := sc.Frame()
		evs, err := dec.Feed(f.Event, f.Data)
		if err != nil {
			t.Fatalf("responses feed failed: %v", err)
		}
		for _, e := range evs {
			if e.Type == ir.EvToolInput {
				argEvents++
			}
		}
		agg.AddAll(evs)
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scanner err: %v", err)
	}
	agg.AddAll(dec.Finish())
	return agg.Response(), argEvents
}

func r239qBChatBridgedArgs(t *testing.T, rawSSE string) string {
	t.Helper()
	upOC, _ := codec.Outbound("responses")
	inIC, _ := codec.Inbound("chat_completions")
	s := bridge.New(upOC.NewStreamDecoder(), inIC.NewStreamEncoder(&ir.Request{Model: "gpt-5.2", Stream: true}))
	var sse bytes.Buffer
	sc := codec.NewFrameScanner(strings.NewReader(rawSSE))
	for sc.Scan() {
		f := sc.Frame()
		fs, err := s.Feed(f.Event, f.Data)
		if err != nil {
			t.Fatalf("bridge feed: %v", err)
		}
		for _, b := range fs {
			sse.Write(b)
		}
	}
	for _, b := range s.Finish() {
		sse.Write(b)
	}
	args := map[int]*strings.Builder{}
	csc := codec.NewFrameScanner(bytes.NewReader(sse.Bytes()))
	for csc.Scan() {
		var chunk struct {
			Choices []struct {
				Delta struct {
					ToolCalls []struct {
						Index    int `json:"index"`
						Function struct {
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(csc.Frame().Data), &chunk) == nil {
			for _, c := range chunk.Choices {
				for _, tc := range c.Delta.ToolCalls {
					if args[tc.Index] == nil {
						args[tc.Index] = &strings.Builder{}
					}
					args[tc.Index].WriteString(tc.Function.Arguments)
				}
			}
		}
	}
	if args[0] == nil {
		return "<none>"
	}
	return args[0].String()
}

func r239qBToolInput(resp *ir.Response) string {
	for _, b := range resp.Content {
		if b.Type == ir.BlockToolUse && b.ToolUse != nil {
			return b.ToolUse.Input
		}
	}
	return "<none>"
}

// Target 1: upstream Responses gateway puts complete arguments on output_item.added
// and then replays those same arguments from scratch in argument delta events.
func TestR239QBResponsesAddedArgsReplayDeltaDuplicate(t *testing.T) {
	raw := `event: response.created
data: {"type":"response.created","response":{"id":"resp_wx01","object":"response","created_at":1766000000,"model":"gpt-5.2","output":[],"status":"in_progress"}}

event: response.output_item.added
data: {"type":"response.output_item.added","output_index":0,"item":{"id":"fc_wx01","type":"function_call","status":"in_progress","call_id":"callWx9kLm2pQ7","name":"lookup_weather","arguments":"{\"city\":\"SF\"}"}}

event: response.function_call_arguments.delta
data: {"type":"response.function_call_arguments.delta","item_id":"fc_wx01","output_index":0,"delta":"{\"city\":"}

event: response.function_call_arguments.delta
data: {"type":"response.function_call_arguments.delta","item_id":"fc_wx01","output_index":0,"delta":"\"SF\"}"}

event: response.function_call_arguments.done
data: {"type":"response.function_call_arguments.done","item_id":"fc_wx01","output_index":0,"arguments":"{\"city\":\"SF\"}"}

event: response.output_item.done
data: {"type":"response.output_item.done","output_index":0,"item":{"id":"fc_wx01","type":"function_call","status":"completed","call_id":"callWx9kLm2pQ7","name":"lookup_weather","arguments":"{\"city\":\"SF\"}"}}

event: response.completed
data: {"type":"response.completed","response":{"id":"resp_wx01","object":"response","created_at":1766000000,"model":"gpt-5.2","status":"completed","output":[{"id":"fc_wx01","type":"function_call","status":"completed","call_id":"callWx9kLm2pQ7","name":"lookup_weather","arguments":"{\"city\":\"SF\"}"}],"usage":{"input_tokens":15,"output_tokens":8,"total_tokens":23}}}
`
	resp, _ := r239qBDecodeAgg(t, raw)
	got := r239qBToolInput(resp)
	if got != `{"city":"SF"}` {
		t.Errorf("IR aggregated tool input = %q, want %q (arguments replayed after added)", got, `{"city":"SF"}`)
	}
	cgot := r239qBChatBridgedArgs(t, raw)
	if cgot != `{"city":"SF"}` {
		t.Errorf("Chat client bridged arguments = %q, want %q", cgot, `{"city":"SF"}`)
	}
}

// Target 2: added carries an opening JSON fragment and deltas replay from start
// including that fragment before appending the remaining bytes.
func TestR239QBResponsesAddedPartialPrefixReplay(t *testing.T) {
	raw := `event: response.created
data: {"type":"response.created","response":{"id":"resp_wx02","object":"response","created_at":1766000001,"model":"gpt-5.2","output":[],"status":"in_progress"}}

event: response.output_item.added
data: {"type":"response.output_item.added","output_index":0,"item":{"id":"fc_wx02","type":"function_call","status":"in_progress","call_id":"callWx9kLm2pQ8","name":"search_docs","arguments":"{\"q\":\""}}

event: response.function_call_arguments.delta
data: {"type":"response.function_call_arguments.delta","item_id":"fc_wx02","output_index":0,"delta":"{\"q\":\""}

event: response.function_call_arguments.delta
data: {"type":"response.function_call_arguments.delta","item_id":"fc_wx02","output_index":0,"delta":"abc\"}"}

event: response.function_call_arguments.done
data: {"type":"response.function_call_arguments.done","item_id":"fc_wx02","output_index":0,"arguments":"{\"q\":\"abc\"}"}

event: response.output_item.done
data: {"type":"response.output_item.done","output_index":0,"item":{"id":"fc_wx02","type":"function_call","status":"completed","call_id":"callWx9kLm2pQ8","name":"search_docs","arguments":"{\"q\":\"abc\"}"}}

event: response.completed
data: {"type":"response.completed","response":{"id":"resp_wx02","object":"response","created_at":1766000001,"model":"gpt-5.2","status":"completed","output":[{"id":"fc_wx02","type":"function_call","status":"completed","call_id":"callWx9kLm2pQ8","name":"search_docs","arguments":"{\"q\":\"abc\"}"}],"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}}}
`
	resp, _ := r239qBDecodeAgg(t, raw)
	got := r239qBToolInput(resp)
	if got != `{"q":"abc"}` {
		t.Errorf("IR aggregated tool input = %q, want %q", got, `{"q":"abc"}`)
	}
	cgot := r239qBChatBridgedArgs(t, raw)
	if cgot != `{"q":"abc"}` {
		t.Errorf("Chat client bridged arguments = %q, want %q", cgot, `{"q":"abc"}`)
	}
}

// Positive control 1: standard incremental Responses argument deltas stay intact.
func TestR239QBPositivePureIncrementalArgs(t *testing.T) {
	raw := `event: response.created
data: {"type":"response.created","response":{"id":"resp_wx03","object":"response","created_at":1766000002,"model":"gpt-5.2","output":[],"status":"in_progress"}}

event: response.output_item.added
data: {"type":"response.output_item.added","output_index":0,"item":{"id":"fc_wx03","type":"function_call","status":"in_progress","call_id":"callWx9kLm2pQ9","name":"get_stock","arguments":""}}

event: response.function_call_arguments.delta
data: {"type":"response.function_call_arguments.delta","item_id":"fc_wx03","output_index":0,"delta":"{\"q\":"}

event: response.function_call_arguments.delta
data: {"type":"response.function_call_arguments.delta","item_id":"fc_wx03","output_index":0,"delta":"\"x\"}"}

event: response.function_call_arguments.done
data: {"type":"response.function_call_arguments.done","item_id":"fc_wx03","output_index":0,"arguments":"{\"q\":\"x\"}"}

event: response.output_item.done
data: {"type":"response.output_item.done","output_index":0,"item":{"id":"fc_wx03","type":"function_call","status":"completed","call_id":"callWx9kLm2pQ9","name":"get_stock","arguments":"{\"q\":\"x\"}"}}

event: response.completed
data: {"type":"response.completed","response":{"id":"resp_wx03","object":"response","created_at":1766000002,"model":"gpt-5.2","status":"completed","output":[{"id":"fc_wx03","type":"function_call","status":"completed","call_id":"callWx9kLm2pQ9","name":"get_stock","arguments":"{\"q\":\"x\"}"}],"usage":{"input_tokens":9,"output_tokens":4,"total_tokens":13}}}
`
	resp, _ := r239qBDecodeAgg(t, raw)
	if got := r239qBToolInput(resp); got != `{"q":"x"}` {
		t.Errorf("pure incremental IR input = %q, want %q", got, `{"q":"x"}`)
	}
	if cgot := r239qBChatBridgedArgs(t, raw); cgot != `{"q":"x"}` {
		t.Errorf("pure incremental Chat args = %q, want %q", cgot, `{"q":"x"}`)
	}
}

// Positive control 2: locked behavior — added arguments are emitted immediately and
// not re-emitted on done when there are no deltas.
func TestR239QBPositiveAddedOnlyArgsNoDeltas(t *testing.T) {
	raw := `event: response.created
data: {"type":"response.created","response":{"id":"resp_wx04","object":"response","created_at":1766000003,"model":"gpt-5.2","output":[],"status":"in_progress"}}

event: response.output_item.added
data: {"type":"response.output_item.added","output_index":0,"item":{"id":"fc_wx04","type":"function_call","status":"in_progress","call_id":"callWx9kLm2pQ10","name":"ping_tool","arguments":"{\"id\":3}"}}

event: response.function_call_arguments.done
data: {"type":"response.function_call_arguments.done","item_id":"fc_wx04","output_index":0,"arguments":"{\"id\":3}"}

event: response.output_item.done
data: {"type":"response.output_item.done","output_index":0,"item":{"id":"fc_wx04","type":"function_call","status":"completed","call_id":"callWx9kLm2pQ10","name":"ping_tool","arguments":"{\"id\":3}"}}

event: response.completed
data: {"type":"response.completed","response":{"id":"resp_wx04","object":"response","created_at":1766000003,"model":"gpt-5.2","status":"completed","output":[{"id":"fc_wx04","type":"function_call","status":"completed","call_id":"callWx9kLm2pQ10","name":"ping_tool","arguments":"{\"id\":3}"}],"usage":{"input_tokens":6,"output_tokens":3,"total_tokens":9}}}
`
	resp, argEvents := r239qBDecodeAgg(t, raw)
	if got := r239qBToolInput(resp); got != `{"id":3}` {
		t.Errorf("added-only IR input = %q, want %q", got, `{"id":3}`)
	}
	if argEvents != 1 {
		t.Errorf("expected 1 immediate EvToolInput event on added, got %d", argEvents)
	}
}
