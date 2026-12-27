package responses

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestStreamDecodeCompletedOnlyToolSnapshotEmitsToolBlock(t *testing.T) {
	resp, _ := feedEvents(t,
		`{"type":"response.created","response":{"id":"r1","model":"gpt-4.1","status":"in_progress"}}`,
		`{"type":"response.completed","response":{"id":"r1","model":"gpt-4.1","status":"completed","output":[{"type":"function_call","id":"fc_1","call_id":"call_1","name":"get_weather","arguments":"{\"city\":\"SF\"}"}]}}`,
	)
	var tools int
	var gotName, gotInput string
	for _, b := range resp.Content {
		if b.Type == ir.BlockToolUse && b.ToolUse != nil {
			tools++
			gotName = b.ToolUse.Name
			gotInput = b.ToolUse.Input
		}
	}
	if tools != 1 || gotName != "get_weather" || !strings.Contains(gotInput, "SF") {
		t.Fatalf("want 1 tool block get_weather with SF input, got tools=%d name=%q input=%q", tools, gotName, gotInput)
	}
	if resp.StopReason != ir.StopToolUse {
		t.Fatalf("stop reason = %v, want StopToolUse", resp.StopReason)
	}
}

func TestStreamDecodePartialSnapshotBackfillsOnlyMissingTool(t *testing.T) {
	resp, _ := feedEvents(t,
		`{"type":"response.created","response":{"id":"r2","model":"gpt-4.1","status":"in_progress"}}`,
		`{"type":"response.output_text.delta","output_index":0,"item_id":"msg_1","content_index":0,"delta":"Checking weather"}`,
		`{"type":"response.completed","response":{"id":"r2","model":"gpt-4.1","status":"completed","output":[`+
			`{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Checking weather","annotations":[]}]},`+
			`{"type":"function_call","id":"fc_9","call_id":"call_9","name":"get_weather","arguments":"{\"city\":\"SF\"}"}`+
			`]}}`,
	)
	var text string
	var tools int
	for _, b := range resp.Content {
		switch b.Type {
		case ir.BlockText:
			text += b.Text
		case ir.BlockToolUse:
			tools++
		}
	}
	if text != "Checking weather" {
		t.Fatalf("streamed text must appear once, got %q", text)
	}
	if tools != 1 {
		t.Fatalf("want 1 tool block from partial snapshot, got %d", tools)
	}
	if resp.StopReason != ir.StopToolUse {
		t.Fatalf("stop reason = %v, want StopToolUse", resp.StopReason)
	}
}

func TestStreamDecodeCompletedSnapshotDoesNotOverrideDivergingClosedItem(t *testing.T) {
	resp, _ := feedEvents(t,
		`{"type":"response.created","response":{"id":"r3","model":"gpt-4.1","status":"in_progress"}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"msg_3","role":"assistant","status":"in_progress","content":[]}}`,
		`{"type":"response.content_part.added","output_index":0,"item_id":"msg_3","content_index":0,"part":{"type":"output_text","text":"","annotations":[]}}`,
		`{"type":"response.output_text.delta","output_index":0,"item_id":"msg_3","content_index":0,"delta":"streamed"}`,
		`{"type":"response.output_text.done","output_index":0,"item_id":"msg_3","content_index":0,"text":"divergent other text"}`,
		`{"type":"response.completed","response":{"id":"r3","model":"gpt-4.1","status":"completed","output":[{"type":"message","id":"msg_3","role":"assistant","status":"completed","content":[{"type":"output_text","text":"divergent other text","annotations":[]}]}]}}`,
	)
	var text string
	for _, b := range resp.Content {
		if b.Type == ir.BlockText {
			text += b.Text
		}
	}
	if text != "streamed" {
		t.Fatalf("diverging snapshot must not overwrite/append to streamed text, got %q", text)
	}
}
