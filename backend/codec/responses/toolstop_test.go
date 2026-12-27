package responses

import (
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestStreamToolBlockImpliesToolUseStopWhenSnapshotOmitsOutput(t *testing.T) {
	// response.completed 不带 output（部分第三方上游如此）时，
	// 只要流里真的下发了工具块，停止原因就应是 tool_use，客户端才会去执行工具。
	for _, doneOnly := range []bool{false, true} {
		d := newStreamDecoder()
		frames := []string{
			`{"type":"response.created","response":{"id":"r_ts","model":"gpt-5","status":"in_progress"}}`,
		}
		if !doneOnly {
			frames = append(frames,
				`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_ts","call_id":"call_ts","name":"f","arguments":""}}`,
				`{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc_ts","delta":"{}"}`)
		}
		frames = append(frames,
			`{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_ts","call_id":"call_ts","name":"f","arguments":"{}"}}`,
			`{"type":"response.completed","response":{"id":"r_ts","model":"gpt-5","status":"completed"}}`)
		var agg ir.Aggregator
		for _, raw := range frames {
			evs, err := d.Feed("", raw)
			if err != nil {
				t.Fatal(err)
			}
			for _, ev := range evs {
				agg.Add(ev)
			}
		}
		resp := agg.Response()
		if len(toolCallsOf(resp)) != 1 || resp.StopReason != ir.StopToolUse {
			t.Fatalf("doneOnly=%v: got stop=%q calls=%+v, want tool_use stop with 1 call", doneOnly, resp.StopReason, toolCallsOf(resp))
		}
	}
}

func TestStreamToolBlockDoesNotOverrideExplicitStopOrRefusal(t *testing.T) {
	// max_tokens 截断优先于 tool_use。
	resp, _ := feedEvents(t,
		`{"type":"response.created","response":{"id":"r_ts2","model":"gpt-5"}}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_t","call_id":"c_t","name":"f","arguments":"{}"}}`,
		`{"type":"response.completed","response":{"id":"r_ts2","model":"gpt-5","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"}}}`)
	if resp.StopReason != ir.StopMaxTokens {
		t.Fatalf("max_tokens must win over tool_use: got %q", resp.StopReason)
	}
	// 拒答优先于 tool_use。
	d := newStreamDecoder()
	var agg ir.Aggregator
	for _, raw := range []string{
		`{"type":"response.created","response":{"id":"r_ts3","model":"gpt-5"}}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_t3","call_id":"c_t3","name":"f","arguments":"{}"}}`,
		`{"type":"response.content_part.added","output_index":1,"content_index":0,"part":{"type":"output_text","text":""}}`,
		`{"type":"response.refusal.delta","output_index":1,"content_index":0,"delta":"no"}`,
		`{"type":"response.completed","response":{"id":"r_ts3","model":"gpt-5","status":"completed"}}`,
	} {
		evs, err := d.Feed("", raw)
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range evs {
			agg.Add(ev)
		}
	}
	if r := agg.Response(); r.StopReason != ir.StopContentFilter {
		t.Fatalf("refusal must win over tool_use: got %q", r.StopReason)
	}
}
