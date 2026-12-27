package anthropic

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func collectEncodedFrames(t *testing.T, frames [][]byte) []map[string]json.RawMessage {
	t.Helper()
	var sb strings.Builder
	for _, fr := range frames {
		sb.Write(fr)
	}
	var out []map[string]json.RawMessage
	sc := codec.NewFrameScanner(strings.NewReader(sb.String()))
	for sc.Scan() {
		f := sc.Frame()
		var raw map[string]json.RawMessage
		if err := json.Unmarshal([]byte(f.Data), &raw); err != nil {
			t.Fatalf("frame data unmarshal: %v (%q)", err, f.Data)
		}
		out = append(out, raw)
	}
	return out
}

func TestAnthropicStreamRequiredKeysAndDenseIndex(t *testing.T) {
	t.Run("index 0 and empty required strings are never omitted", func(t *testing.T) {
		e := newStreamEncoder()
		var all [][]byte
		push := func(ev ir.Event) {
			out, err := e.Encode(ev)
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			all = append(all, out...)
		}
		push(ir.Event{Type: ir.EvMessageStart, Model: "m"})
		push(ir.Event{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockText}})
		push(ir.Event{Type: ir.EvTextDelta, Index: 0, Text: ""})
		push(ir.Event{Type: ir.EvBlockStop, Index: 0})
		push(ir.Event{Type: ir.EvBlockStart, Index: 5, Block: &ir.Block{Type: ir.BlockThinking, Thinking: &ir.Thinking{}}})
		push(ir.Event{Type: ir.EvThinkingDelta, Index: 5, Text: ""})
		push(ir.Event{Type: ir.EvBlockStop, Index: 5})
		// 不带 usage 的 message_delta 也必须写出非空 usage 与 output_tokens。
		push(ir.Event{Type: ir.EvMessageDelta, StopReason: ir.StopEndTurn})
		push(ir.Event{Type: ir.EvMessageStop})
		all = append(all, e.Finish()...)

		frames := collectEncodedFrames(t, all)
		wantDenseIndex := func(raw map[string]json.RawMessage, want int) {
			t.Helper()
			v, ok := raw["index"]
			if !ok {
				t.Fatalf("frame missing required index: %v", raw)
			}
			var got int
			if err := json.Unmarshal(v, &got); err != nil || got != want {
				t.Fatalf("index = %s, want %d", v, want)
			}
		}

		// start(0) → delta(0) → stop(0) → start(1) → ...
		var sawStart0, sawDelta0, sawStop0 bool
		for _, raw := range frames {
			var typ string
			_ = json.Unmarshal(raw["type"], &typ)
			switch typ {
			case evContentBlockStart:
				v, ok := raw["index"]
				if !ok {
					t.Fatalf("content_block_start missing index: %v", raw)
				}
				if string(v) == "0" {
					sawStart0 = true
					var cb map[string]json.RawMessage
					_ = json.Unmarshal(raw["content_block"], &cb)
					if _, ok := cb["text"]; !ok {
						t.Fatalf("text block start missing required text key: %s", raw["content_block"])
					}
				}
				if string(v) == "1" {
					var cb map[string]json.RawMessage
					_ = json.Unmarshal(raw["content_block"], &cb)
					if _, ok := cb["thinking"]; !ok {
						t.Fatalf("thinking block start missing required thinking key: %s", raw["content_block"])
					}
					if _, ok := cb["signature"]; !ok {
						t.Fatalf("thinking block start missing required signature key: %s", raw["content_block"])
					}
				}
			case evContentBlockDelta:
				var d map[string]json.RawMessage
				_ = json.Unmarshal(raw["delta"], &d)
				var dt string
				_ = json.Unmarshal(d["type"], &dt)
				if dt == deltaText {
					wantDenseIndex(raw, 0)
					sawDelta0 = true
					if _, ok := d["text"]; !ok {
						t.Fatalf("text_delta missing required text key: %s", raw["delta"])
					}
				}
			case evContentBlockStop:
				if string(raw["index"]) == "0" {
					sawStop0 = true
				}
			case evMessageDelta:
				if len(raw["usage"]) == 0 || string(raw["usage"]) == "null" {
					t.Fatalf("message_delta missing usage: %v", raw)
				}
				var u map[string]json.RawMessage
				_ = json.Unmarshal(raw["usage"], &u)
				if _, ok := u["output_tokens"]; !ok {
					t.Fatalf("message_delta usage missing output_tokens: %s", raw["usage"])
				}
			case evPing, evMessageStart, evMessageStop:
				if _, hasIdx := raw["index"]; hasIdx {
					t.Fatalf("non-block frame %s must not carry synthetic index: %v", typ, raw)
				}
			}
		}
		if !sawStart0 || !sawDelta0 || !sawStop0 {
			t.Fatalf("expected index=0 block start/delta/stop frames, got %v %v %v", sawStart0, sawDelta0, sawStop0)
		}
	})

	t.Run("empty string partial_json is emitted and sparse indices stay dense", func(t *testing.T) {
		e := newStreamEncoder()
		// 上游 index=3 工具块发空参数增量，且此前跳过 index=0 的空壳媒体块（index=4 文本块随后）。
		inputs := []ir.Event{
			{Type: ir.EvMessageStart},
			{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockImage, Media: &ir.Media{}}},
			{Type: ir.EvBlockStart, Index: 3, Block: &ir.Block{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "call_x", Name: "f"}}},
			{Type: ir.EvToolInput, Index: 3, Text: ""},
			{Type: ir.EvBlockStop, Index: 3},
			{Type: ir.EvBlockStart, Index: 7, Block: &ir.Block{Type: ir.BlockText}},
			{Type: ir.EvTextDelta, Index: 7, Text: "hi"},
			{Type: ir.EvBlockStop, Index: 7},
			{Type: ir.EvMessageDelta, StopReason: ir.StopToolUse},
			{Type: ir.EvMessageStop},
		}
		var frames []map[string]json.RawMessage
		for _, ev := range inputs {
			out, err := e.Encode(ev)
			if err != nil {
				t.Fatal(err)
			}
			frames = append(frames, collectEncodedFrames(t, out)...)
		}
		frames = append(frames, collectEncodedFrames(t, e.Finish())...)

		var startIdx, deltaIdx, stopIdx []string
		sawEmptyPartial := false
		for _, raw := range frames {
			var typ string
			_ = json.Unmarshal(raw["type"], &typ)
			switch typ {
			case evContentBlockStart:
				startIdx = append(startIdx, string(raw["index"]))
			case evContentBlockDelta:
				deltaIdx = append(deltaIdx, string(raw["index"]))
				if strings.Contains(string(raw["delta"]), `"partial_json":""`) {
					sawEmptyPartial = true
				}
			case evContentBlockStop:
				stopIdx = append(stopIdx, string(raw["index"]))
			}
		}
		if strings.Join(startIdx, ",") != "0,1" {
			t.Fatalf("dense start indices = %v, want [0 1] (skipped block must not leave hole)", startIdx)
		}
		if strings.Join(deltaIdx, ",") != "0,1" {
			t.Fatalf("dense delta indices = %v, want [0 1]", deltaIdx)
		}
		if strings.Join(stopIdx, ",") != "0,1" {
			t.Fatalf("dense stop indices = %v, want [0 1]", stopIdx)
		}
		if !sawEmptyPartial {
			t.Fatal("expected explicit partial_json:\"\" frame")
		}
	})
}
