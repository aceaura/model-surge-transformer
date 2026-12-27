package responses

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func runUnnamedStream(t *testing.T, frames []string) (*ir.Response, []ir.Event, []string) {
	t.Helper()
	d := newStreamDecoder()
	var agg ir.Aggregator
	var all []ir.Event
	for _, raw := range frames {
		evs, err := d.Feed("", raw)
		if err != nil {
			t.Fatalf("Feed: %v\n%s", err, raw)
		}
		for _, ev := range evs {
			agg.Add(ev)
		}
		all = append(all, evs...)
	}
	for _, ev := range d.Finish() {
		agg.Add(ev)
	}
	all = append(all, d.Finish()...)
	return agg.Response(), all, d.Notes()
}

func TestUnnamedFunctionCallResolvesAtItemDone(t *testing.T) {
	resp, all, notes := runUnnamedStream(t, []string{
		`{"type":"response.created","response":{"id":"resp_u1","model":"gpt-5","status":"in_progress"}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_u1","call_id":"call_u1","name":"","arguments":""}}`,
		`{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc_u1","delta":"{\"a\":"}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_u1","call_id":"call_u1","name":"get_weather","arguments":"{\"a\":1}"}}`,
		`{"type":"response.completed","response":{"id":"resp_u1","model":"gpt-5","status":"completed","output":[{"type":"function_call","id":"fc_u1","call_id":"call_u1","name":"get_weather","arguments":"{\"a\":1}"}]}}`,
	})
	calls := toolCallsOf(resp)
	if len(calls) != 1 || calls[0].Name != "get_weather" || calls[0].Input != `{"a":1}` || calls[0].ID != "call_u1" {
		t.Fatalf("unexpected tool calls: %+v", calls)
	}
	starts, stops := 0, 0
	for _, ev := range all {
		if ev.Type == ir.EvBlockStart {
			starts++
			if ev.Block == nil || ev.Block.ToolUse == nil || ev.Block.ToolUse.Name == "" {
				t.Fatalf("emitted tool block with empty name: %+v", ev)
			}
		}
		if ev.Type == ir.EvBlockStop {
			stops++
		}
	}
	if starts != 1 || stops != 1 {
		t.Fatalf("expected exactly one block start/stop, got %d/%d", starts, stops)
	}
	assertNoLossNotes(t, notes)
}

func TestUnnamedFunctionCallResolvesFromCompletedSnapshot(t *testing.T) {
	// Case A: done also unnamed (marks slot closed); completed.output has final name.
	// Case B: no done frame at all; completed.output carries the finalized item.
	for _, withUnnamedDone := range []bool{true, false} {
		frames := []string{
			`{"type":"response.created","response":{"id":"resp_u2","model":"gpt-5","status":"in_progress"}}`,
			`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_u2","call_id":"call_u2","name":"","arguments":""}}`,
			`{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc_u2","delta":"{\"city\":\"Hang"}`,
		}
		if withUnnamedDone {
			frames = append(frames, `{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_u2","call_id":"call_u2","name":"","arguments":""}}`)
		}
		frames = append(frames, `{"type":"response.completed","response":{"id":"resp_u2","model":"gpt-5","status":"completed","output":[{"type":"function_call","id":"fc_u2","call_id":"call_u2","name":"get_weather","arguments":"{\"city\":\"Hangzhou\"}"}]}}`)

		resp, all, notes := runUnnamedStream(t, frames)
		calls := toolCallsOf(resp)
		if len(calls) != 1 || calls[0].Name != "get_weather" || calls[0].Input != `{"city":"Hangzhou"}` {
			t.Fatalf("withUnnamedDone=%v: unexpected tool calls: %+v (notes=%v)", withUnnamedDone, calls, notes)
		}
		for _, ev := range all {
			if ev.Type == ir.EvBlockStart && (ev.Block == nil || ev.Block.ToolUse == nil || ev.Block.ToolUse.Name == "") {
				t.Fatalf("withUnnamedDone=%v: emitted block with empty name: %+v", withUnnamedDone, ev)
			}
		}
		assertNoLossNotes(t, notes)
	}
}

func TestUnnamedCustomToolCallResolvesAtItemDone(t *testing.T) {
	resp, _, notes := runUnnamedStream(t, []string{
		`{"type":"response.created","response":{"id":"resp_uc","model":"gpt-5","status":"in_progress"}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"custom_tool_call","id":"ctc_u1","call_id":"call_uc1","name":"","input":""}}`,
		`{"type":"response.custom_tool_call_input.delta","output_index":0,"item_id":"ctc_u1","delta":"echo hi"}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"custom_tool_call","id":"ctc_u1","call_id":"call_uc1","name":"shell","input":"echo hi"}}`,
		`{"type":"response.completed","response":{"id":"resp_uc","model":"gpt-5","status":"completed"}}`,
	})
	calls := toolCallsOf(resp)
	if len(calls) != 1 || calls[0].Name != "shell" || calls[0].Kind != ir.ToolCustom || calls[0].InputText != "echo hi" {
		t.Fatalf("unexpected custom tool calls: %+v (notes=%v)", calls, notes)
	}
}

func TestUnnamedToolCallNeverNamedDroppedWithoutEmptyBlock(t *testing.T) {
	resp, all, notes := runUnnamedStream(t, []string{
		`{"type":"response.created","response":{"id":"resp_u3","model":"gpt-5","status":"in_progress"}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_u3","call_id":"call_u3","name":"","arguments":""}}`,
		`{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc_u3","delta":"{\"x\":1}"}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_u3","call_id":"call_u3","name":"","arguments":"{\"x\":1}"}}`,
		`{"type":"response.completed","response":{"id":"resp_u3","model":"gpt-5","status":"completed","output":[]}}`,
	})
	if len(toolCallsOf(resp)) != 0 {
		t.Fatalf("never-named tool call must not emit a tool block: %+v", toolCallsOf(resp))
	}
	for _, ev := range all {
		if ev.Type == ir.EvBlockStart && ev.Block != nil && ev.Block.Type == ir.BlockToolUse {
			t.Fatalf("emitted tool block despite missing name: %+v", ev)
		}
	}
	joined := strings.Join(notes, "\n")
	if !strings.Contains(joined, noteToolUnnamedDropped) {
		t.Fatalf("expected noteToolUnnamedDropped in notes, got %v", notes)
	}
}
