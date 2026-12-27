package responses

import (
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR216FinishToolCallItemDriftedOutputIndexStillReusesOpenBlock(t *testing.T) {
	t.Run("drifted done after added and delta does not duplicate tool call", func(t *testing.T) {
		d := newStreamDecoder()
		var agg ir.Aggregator
		var starts, stops int
		feed := func(raw string) {
			evs, err := d.Feed("", raw)
			if err != nil {
				t.Fatalf("Feed err: %v", err)
			}
			for _, ev := range evs {
				if ev.Type == ir.EvBlockStart {
					starts++
				}
				if ev.Type == ir.EvBlockStop {
					stops++
				}
				agg.Add(ev)
			}
		}
		feed(`{"type":"response.created","response":{"id":"resp_r215","model":"gpt-test","status":"in_progress"}}`)
		feed(`{"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","id":"fc_r215","call_id":"call_r215","name":"get_weather","arguments":""}}`)
		feed(`{"type":"response.function_call_arguments.delta","output_index":1,"item_id":"fc_r215","delta":"{\"city\":\"SF\""}`)
		// Non-canonical upstream omits/drifts output_index (defaults to 0) on output_item.done;
		// item identity still resolves via item_id fc_r215 -> output slot 1.
		feed(`{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_r215","call_id":"call_r215","name":"get_weather","arguments":"{\"city\":\"SF\"}"}}`)

		stopsAtDone := stops
		feed(`{"type":"response.completed","response":{"id":"resp_r215","status":"completed","output":[{"type":"reasoning","id":"rs_0","summary":[]},{"type":"function_call","id":"fc_r215","call_id":"call_r215","name":"get_weather","arguments":"{\"city\":\"SF\"}"}]}}`)
		for _, ev := range d.Finish() {
			agg.Add(ev)
		}

		calls := toolCallsOf(agg.Response())
		if len(calls) != 1 {
			t.Fatalf("expected 1 tool call after drifted output_item.done, got %d: %+v (starts=%d stopsAtDone=%d stops=%d)", len(calls), calls, starts, stopsAtDone, stops)
		}
		if calls[0].ID != "call_r215" || calls[0].Name != "get_weather" || calls[0].Input != `{"city":"SF"}` {
			t.Fatalf("unexpected tool call: ID=%q Name=%q Input=%q", calls[0].ID, calls[0].Name, calls[0].Input)
		}
		if stopsAtDone != 1 {
			t.Fatalf("expected tool block closed at output_item.done (stopsAtDone=%d, want 1)", stopsAtDone)
		}
	})

	t.Run("early pending delta then done with omitted output_index closes on item done", func(t *testing.T) {
		d := newStreamDecoder()
		var agg ir.Aggregator
		var starts, stops int
		feed := func(raw string) {
			evs, err := d.Feed("", raw)
			if err != nil {
				t.Fatalf("Feed err: %v", err)
			}
			for _, ev := range evs {
				if ev.Type == ir.EvBlockStart {
					starts++
				}
				if ev.Type == ir.EvBlockStop {
					stops++
				}
				agg.Add(ev)
			}
		}
		feed(`{"type":"response.created","response":{"id":"resp_r216","model":"gpt-test","status":"in_progress"}}`)
		feed(`{"type":"response.function_call_arguments.delta","output_index":4,"item_id":"fc_pending4","delta":"{\"a\":1}"}`)
		feed(`{"type":"response.output_item.done","item_id":"fc_pending4","item":{"type":"function_call","id":"fc_pending4","call_id":"call_p4","name":"f","arguments":"{\"a\":1}"}}`)

		stopsAtDone := stops
		feed(`{"type":"response.completed","response":{"id":"resp_r216","status":"completed"}}`)
		for _, ev := range d.Finish() {
			agg.Add(ev)
		}

		if stopsAtDone != 1 {
			t.Fatalf("tool block must be closed by itemDone even when done omits output_index: stopsAtDone=%d, want 1", stopsAtDone)
		}
		calls := toolCallsOf(agg.Response())
		if len(calls) != 1 || calls[0].ID != "call_p4" || calls[0].Input != `{"a":1}` {
			t.Fatalf("expected single tool call call_p4 with {\"a\":1}, got %+v", calls)
		}
		if starts != stops {
			t.Fatalf("unbalanced block start/stop: starts=%d stops=%d", starts, stops)
		}
	})
}

func TestR216FinishToolCallItemCanonicalOrderPositiveControl(t *testing.T) {
	resp, notes := feedEvents(t,
		`{"type":"response.created","response":{"id":"r_ok","status":"in_progress"}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_ok","call_id":"call_ok","name":"f","arguments":""}}`,
		`{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc_ok","delta":"{\"x\":1}"}`,
		`{"type":"response.function_call_arguments.done","output_index":0,"item_id":"fc_ok","arguments":"{\"x\":1}"}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_ok","call_id":"call_ok","name":"f","arguments":"{\"x\":1}"}}`,
		`{"type":"response.completed","response":{"id":"r_ok","status":"completed"}}`,
	)
	calls := toolCallsOf(resp)
	if len(calls) != 1 || calls[0].ID != "call_ok" || calls[0].Input != `{"x":1}` {
		t.Fatalf("canonical control tool calls wrong: %+v", calls)
	}
	assertNoLossNotes(t, notes)
}
