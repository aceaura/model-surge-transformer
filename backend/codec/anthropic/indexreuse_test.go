package anthropic

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestAnthropicStreamIndexReuseAfterStopAllocatesDistinctIRBlocks(t *testing.T) {
	raw := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[],"stop_reason":null,"usage":{"input_tokens":3,"output_tokens":1}}}`,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello"}}`,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":0}`,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_1","name":"get_weather","input":{}}}`,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"city\":\"Paris\"}"}}`,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":0}`,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"World"}}`,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":0}`,
		`event: message_delta`,
		`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":20}}`,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		"",
	}, "\n")

	dec := newStreamDecoder()
	var agg ir.Aggregator
	var all []ir.Event
	for _, line := range strings.Split(raw, "\n") {
		if strings.HasPrefix(line, "event: ") {
			continue
		}
		if strings.HasPrefix(line, "data: ") {
			evs, err := dec.Feed("", strings.TrimPrefix(line, "data: "))
			if err != nil {
				t.Fatalf("Feed: %v", err)
			}
			for _, ev := range evs {
				agg.Add(ev)
			}
			all = append(all, evs...)
		}
	}
	for _, ev := range dec.Finish() {
		agg.Add(ev)
	}
	resp := agg.Response()
	if len(resp.Content) != 3 {
		t.Fatalf("expected 3 IR blocks, got %d: %+v", len(resp.Content), resp.Content)
	}
	if resp.Content[0].Type != ir.BlockText || resp.Content[0].Text != "Hello" {
		t.Fatalf("block 0 wrong: %+v", resp.Content[0])
	}
	if resp.Content[1].Type != ir.BlockToolUse || resp.Content[1].ToolUse.Name != "get_weather" || resp.Content[1].ToolUse.Input != `{"city":"Paris"}` {
		t.Fatalf("block 1 wrong: %+v", resp.Content[1])
	}
	if resp.Content[2].Type != ir.BlockText || resp.Content[2].Text != "World" {
		t.Fatalf("block 2 wrong: %+v", resp.Content[2])
	}
	// IR 索引必须两两不同，开闭配对。
	starts, stops := map[int]int{}, map[int]int{}
	for _, ev := range all {
		if ev.Type == ir.EvBlockStart {
			starts[ev.Index]++
		}
		if ev.Type == ir.EvBlockStop {
			stops[ev.Index]++
		}
	}
	for idx, n := range starts {
		if n != 1 || stops[idx] != 1 {
			t.Fatalf("unbalanced block idx=%d starts=%d stops=%d", idx, n, stops[idx])
		}
	}
	if len(starts) != 3 {
		t.Fatalf("expected 3 distinct block indices, got %v", starts)
	}
}
