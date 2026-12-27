package responses

import (
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestDoneOnlyEmitsMessageStartBeforeBlockStart(t *testing.T) {
	streams := [][]string{
		{`{"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"m1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"hello"}]}}`},
		{`{"type":"response.output_text.done","output_index":0,"content_index":0,"text":"world"}`},
		{`{"type":"response.refusal.done","output_index":0,"content_index":0,"refusal":"no"}`},
		{`{"type":"response.reasoning_text.done","output_index":0,"content_index":0,"text":"think"}`},
	}
	for i, s := range streams {
		frames := append([]string{}, s...)
		frames = append(frames, `{"type":"response.completed","response":{"id":"r1","model":"gpt-x","status":"completed","output":[]}}`)
		evs := feedRaw(t, frames...)
		startIdx, blockStartIdx := -1, -1
		for j, e := range evs {
			if e.Type == ir.EvMessageStart && startIdx < 0 {
				startIdx = j
			}
			if e.Type == ir.EvBlockStart && blockStartIdx < 0 {
				blockStartIdx = j
			}
		}
		if startIdx < 0 || (blockStartIdx >= 0 && startIdx > blockStartIdx) {
			t.Errorf("case %d: EvMessageStart must precede first EvBlockStart, got start=%d blockStart=%d evs=%v", i, startIdx, blockStartIdx, evs)
		}
	}
}
