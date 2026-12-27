package responses_test

import (
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r217RunStream(t *testing.T, frames []string) ([]ir.Block, int) {
	t.Helper()
	oc, ok := codec.Outbound(codec.ProtocolResponses)
	if !ok {
		t.Fatal("responses outbound missing")
	}
	d := oc.NewStreamDecoder()
	var agg ir.Aggregator
	starts := 0
	feed := func(raw string) {
		evs, err := d.Feed("", raw)
		if err != nil {
			t.Fatalf("Feed err: %v on %s", err, raw)
		}
		for _, ev := range evs {
			if ev.Type == ir.EvBlockStart && ev.Block != nil && ev.Block.Type == ir.BlockToolUse {
				starts++
			}
			agg.Add(ev)
		}
	}
	for _, f := range frames {
		feed(f)
	}
	for _, ev := range d.Finish() {
		agg.Add(ev)
	}
	var tools []ir.Block
	for _, b := range agg.Response().Content {
		if b.Type == ir.BlockToolUse {
			tools = append(tools, b)
		}
	}
	return tools, starts
}

func TestR217DuplicateToolItemDoneDoesNotReopenBlock(t *testing.T) {
	done := `{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fcWx9kLm2pQ7","call_id":"callWx9kLm2pQ7","name":"f","arguments":"{\"x\":1}"}}`
	tools, starts := r217RunStream(t, []string{
		`{"type":"response.created","response":{"id":"r1","model":"gpt-5","status":"in_progress"}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fcWx9kLm2pQ7","call_id":"callWx9kLm2pQ7","name":"f","arguments":""}}`,
		`{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fcWx9kLm2pQ7","delta":"{\"x\":1}"}`,
		done,
		done,
		`{"type":"response.completed","response":{"id":"r1","status":"completed","output":[{"type":"function_call","id":"fcWx9kLm2pQ7","call_id":"callWx9kLm2pQ7","name":"f","arguments":"{\"x\":1}"}]}}`,
	})
	if len(tools) != 1 || starts != 1 {
		t.Fatalf("want 1 aggregated tool and 1 block start, got tools=%d starts=%d", len(tools), starts)
	}
	if tools[0].ToolUse.ID != "callWx9kLm2pQ7" || tools[0].ToolUse.Input != `{"x":1}` {
		t.Fatalf("unexpected tool use: %+v", tools[0].ToolUse)
	}
}

func TestR217CompactedSnapshotAfterDriftedDoneNoDuplicate(t *testing.T) {
	tools, starts := r217RunStream(t, []string{
		`{"type":"response.created","response":{"id":"r2","model":"gpt-5","status":"in_progress"}}`,
		`{"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","id":"fc_b1","call_id":"call_b1","name":"get_weather","arguments":""}}`,
		`{"type":"response.function_call_arguments.delta","output_index":1,"item_id":"fc_b1","delta":"{\"city\":\"SF\""}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_b1","call_id":"call_b1","name":"get_weather","arguments":"{\"city\":\"SF\"}"}}`,
		`{"type":"response.completed","response":{"id":"r2","status":"completed","output":[{"type":"function_call","id":"fc_b1","call_id":"call_b1","name":"get_weather","arguments":"{\"city\":\"SF\"}"}]}}`,
	})
	if len(tools) != 1 || starts != 1 {
		t.Fatalf("want 1 tool after compacted snapshot, got tools=%d starts=%d", len(tools), starts)
	}
	if tools[0].ToolUse.Input != `{"city":"SF"}` {
		t.Fatalf("input = %q, want {\"city\":\"SF\"}", tools[0].ToolUse.Input)
	}
}

func TestR217CanonicalToolDoneUnchanged(t *testing.T) {
	tools, starts := r217RunStream(t, []string{
		`{"type":"response.created","response":{"id":"r3","model":"gpt-5","status":"in_progress"}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_ok","call_id":"call_ok","name":"f","arguments":""}}`,
		`{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc_ok","delta":"{\"x\":2}"}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_ok","call_id":"call_ok","name":"f","arguments":"{\"x\":2}"}}`,
		`{"type":"response.completed","response":{"id":"r3","status":"completed","output":[{"type":"function_call","id":"fc_ok","call_id":"call_ok","name":"f","arguments":"{\"x\":2}"}]}}`,
	})
	if len(tools) != 1 || starts != 1 || tools[0].ToolUse.Input != `{"x":2}` {
		t.Fatalf("canonical case changed: tools=%d starts=%d input=%q", len(tools), starts, tools[0].ToolUse.Input)
	}
}
