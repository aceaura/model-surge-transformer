package gemini

import (
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestStreamFunctionCallDuplicateNonEmptyIDDeduped(t *testing.T) {
	feedCalls := func(frames ...string) ([]string, []string) {
		d := newStreamDecoder()
		var ids []string
		toolBlocks := 0
		_ = toolBlocks
		for _, f := range frames {
			evs, err := d.Feed("", f)
			if err != nil {
				t.Fatalf("Feed: %v", err)
			}
			for _, e := range evs {
				if e.Type == ir.EvBlockStart && e.Block != nil && e.Block.Type == ir.BlockToolUse {
					id := ""
					if e.Block.ToolUse != nil {
						id = e.Block.ToolUse.ID
					}
					ids = append(ids, id)
				}
			}
		}
		return ids, d.Notes()
	}

	// 1. 跨帧累计快照重复同一非空 id：只保留一次
	f1 := `{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"call_1","name":"get_weather","args":{"city":"Paris"}}}]}}]}`
	f2 := `{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"call_1","name":"get_weather","args":{"city":"Paris"}}}]},"finishReason":"STOP"}]}`
	ids, notes := feedCalls(f1, f2)
	if len(ids) != 1 || ids[0] != "call_1" {
		t.Fatalf("expected 1 tool call call_1, got %v", ids)
	}
	if len(notes) != 0 {
		t.Fatalf("expected no notes for dedup, got %v", notes)
	}

	// 2. 同帧两个不同 id 的并行调用都保留
	fBoth := `{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"call_1","name":"f","args":{"x":1}}},{"functionCall":{"id":"call_2","name":"f","args":{"x":1}}}]},"finishReason":"STOP"}]}`
	ids2, _ := feedCalls(fBoth)
	if len(ids2) != 2 || ids2[0] != "call_1" || ids2[1] != "call_2" {
		t.Fatalf("parallel distinct ids must both survive: %v", ids2)
	}

	// 3. 无 id 的同名调用不去重，各得唯一合成 id
	fn1 := `{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"f","args":{"x":1}}}]}}]}`
	ids3, _ := feedCalls(fn1, fn1)
	if len(ids3) != 2 || ids3[0] == ids3[1] || ids3[0] == "" {
		t.Fatalf("no-id calls must not be merged: %v", ids3)
	}
}
