package gemini

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func runGeminiStreamDec(t *testing.T, frames ...string) (*ir.Aggregator, []string, []ir.Event) {
	t.Helper()
	dec := newStreamDecoder()
	agg := &ir.Aggregator{}
	var all []ir.Event
	for _, f := range frames {
		evs, err := dec.Feed("", f)
		if err != nil {
			t.Fatalf("feed: %v", err)
		}
		all = append(all, evs...)
		for _, ev := range evs {
			agg.Add(ev)
		}
	}
	tail := dec.Finish()
	all = append(all, tail...)
	for _, ev := range tail {
		agg.Add(ev)
	}
	return agg, codec.DedupeNotes(dec.Notes()), all
}

func toolBlocks(resp *ir.Response) []*ir.Block {
	var out []*ir.Block
	for i := range resp.Content {
		if resp.Content[i].Type == ir.BlockToolUse && resp.Content[i].ToolUse != nil {
			out = append(out, &resp.Content[i])
		}
	}
	return out
}

func assertBlockSequenceWellFormed(t *testing.T, evs []ir.Event) {
	t.Helper()
	open := map[int]bool{}
	for _, ev := range evs {
		switch ev.Type {
		case ir.EvBlockStart:
			if open[ev.Index] {
				t.Fatalf("block %d started twice without stop", ev.Index)
			}
			open[ev.Index] = true
		case ir.EvToolInput, ir.EvTextDelta, ir.EvThinkingDelta:
			if !open[ev.Index] {
				t.Fatalf("delta for non-open block %d: %+v", ev.Index, ev)
			}
		case ir.EvBlockStop:
			if !open[ev.Index] {
				t.Fatalf("stop for non-open block %d", ev.Index)
			}
			delete(open, ev.Index)
		}
	}
	if len(open) != 0 {
		t.Fatalf("blocks still open after Finish: %v", open)
	}
}

func TestR42ProgressiveStringChunksAssembleAndCloseLossless(t *testing.T) {
	agg, notes, evs := runGeminiStreamDec(t,
		`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"get_weather","partialArgs":[{"jsonPath":"$.location","stringValue":"San","willContinue":true}],"willContinue":true}}]}}]}`,
		`{"candidates":[{"content":{"parts":[{"functionCall":{"partialArgs":[{"jsonPath":"$.location","stringValue":" Francisco","willContinue":true}],"willContinue":true}}]}}]}`,
		// 内层 willContinue 仍 true 但外层 false：字符串已闭合，但内层说没完时不关块——
		// 这里内层给了 false，正常收口。
		`{"candidates":[{"content":{"parts":[{"functionCall":{"partialArgs":[{"jsonPath":"$.location","willContinue":false}],"willContinue":false}}]}}]}`,
		`{"candidates":[{"finishReason":"STOP","content":{"parts":[]}}]}`,
	)
	resp := agg.Response()
	tbs := toolBlocks(resp)
	if len(tbs) != 1 || tbs[0].ToolUse.Name != "get_weather" {
		t.Fatalf("tool blocks = %+v, want 1 get_weather", resp.Content)
	}
	if tbs[0].ToolUse.Input != `{"location":"San Francisco"}` {
		t.Fatalf("assembled input = %q", tbs[0].ToolUse.Input)
	}
	if resp.StopReason != ir.StopToolUse {
		t.Fatalf("stop reason = %q, want tool_use", resp.StopReason)
	}
	if len(notes) != 0 {
		t.Fatalf("normal progressive assembly must not emit loss notes: %v", notes)
	}
	assertBlockSequenceWellFormed(t, evs)
}

func TestR42InnerWillContinueKeepsSlotOpenAcrossOuterFalse(t *testing.T) {
	agg, _, evs := runGeminiStreamDec(t,
		`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"search","partialArgs":[{"jsonPath":"$.q","stringValue":"abc","willContinue":true}],"willContinue":true}}]}}]}`,
		// 外层 willContinue:false 但内层 string 仍 willContinue:true → 不关块。
		`{"candidates":[{"content":{"parts":[{"functionCall":{"partialArgs":[{"jsonPath":"$.q","stringValue":"def","willContinue":true}],"willContinue":false}}]}}]}`,
		// 无名收尾空壳 → 关字符串引号并关块。
		`{"candidates":[{"content":{"parts":[{"functionCall":{}}]}}]}`,
		`{"candidates":[{"finishReason":"STOP","content":{"parts":[]}}]}`,
	)
	tbs := toolBlocks(agg.Response())
	if len(tbs) != 1 || tbs[0].ToolUse.Input != `{"q":"abcdef"}` {
		t.Fatalf("inner willContinue slot closed too early: %+v", tbs)
	}
	assertBlockSequenceWellFormed(t, evs)
}

func TestR42NestedObjectArrayTerminatorsAndSparseGuard(t *testing.T) {
	agg, notes, evs := runGeminiStreamDec(t,
		`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"cook","partialArgs":[
			{"jsonPath":"$.recipe.name","stringValue":"Lasagna"},
			{"jsonPath":"$.recipe.tags[]"},
			{"jsonPath":"$.recipe.tags[0]","stringValue":"pasta"},
			{"jsonPath":"$.recipe.tags[5]","stringValue":"sparse_hole"}
		],"willContinue":true}}]}}]}`,
		`{"candidates":[{"content":{"parts":[{"functionCall":{"partialArgs":[
			{"jsonPath":"$.recipe.tags[]","willContinue":false},
			{"jsonPath":"$.recipe.servings","numberValue":4},
			{"jsonPath":"$.recipe.vegetarian","boolValue":false},
			{"jsonPath":"$.recipe.note","nullValue":null}
		],"willContinue":false}}]}}]}`,
		`{"candidates":[{"finishReason":"STOP","content":{"parts":[]}}]}`,
	)
	tbs := toolBlocks(agg.Response())
	if len(tbs) != 1 {
		t.Fatalf("tool blocks = %d", len(tbs))
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(tbs[0].ToolUse.Input), &got); err != nil {
		t.Fatalf("assembled args invalid JSON: %q err=%v", tbs[0].ToolUse.Input, err)
	}
	raw, _ := json.Marshal(got)
	want := `{"recipe":{"name":"Lasagna","note":null,"servings":4,"tags":["pasta"],"vegetarian":false}}`
	if string(raw) != want {
		t.Fatalf("assembled JSON = %s, want %s", raw, want)
	}
	if strings.Contains(tbs[0].ToolUse.Input, "sparse_hole") {
		t.Fatalf("sparse array hole must be rejected: %s", tbs[0].ToolUse.Input)
	}
	if len(notes) != 0 {
		t.Fatalf("unexpected notes: %v", notes)
	}
	assertBlockSequenceWellFormed(t, evs)
}

func TestR42LoneTerminalShellAndTextTransitionNoGhostTool(t *testing.T) {
	agg, notes, evs := runGeminiStreamDec(t,
		`{"candidates":[{"content":{"parts":[{"functionCall":{}}]}}]}`,
		`{"candidates":[{"content":{"parts":[{"functionCall":{"willContinue":false}}]}}]}`,
		`{"candidates":[{"content":{"parts":[{"text":"hello"}]}}]}`,
		`{"candidates":[{"finishReason":"STOP","content":{"parts":[]}}]}`,
	)
	resp := agg.Response()
	if len(toolBlocks(resp)) != 0 {
		t.Fatalf("lone unnamed shell must not create ghost tool: %+v", resp.Content)
	}
	if len(notes) != 0 {
		t.Fatalf("unexpected notes for ignored shells: %v", notes)
	}
	assertBlockSequenceWellFormed(t, evs)
}

func TestR42ProgressiveFollowedByTextClosesToolBeforeTextBlock(t *testing.T) {
	agg, _, evs := runGeminiStreamDec(t,
		`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"f","partialArgs":[{"jsonPath":"$.a","numberValue":1}],"willContinue":true}}]}}]}`,
		`{"candidates":[{"content":{"parts":[{"text":"after"}]}}]}`,
		`{"candidates":[{"finishReason":"STOP","content":{"parts":[]}}]}`,
	)
	resp := agg.Response()
	if len(resp.Content) != 2 || resp.Content[0].Type != ir.BlockToolUse || resp.Content[1].Type != ir.BlockText {
		t.Fatalf("expected tool block then text block, got %+v", resp.Content)
	}
	if resp.Content[0].ToolUse.Input != `{"a":1}` {
		t.Fatalf("first progressive input = %q", resp.Content[0].ToolUse.Input)
	}
	assertBlockSequenceWellFormed(t, evs)
}

func TestR42OrphanPartialArgsDroppedWithLossNote(t *testing.T) {
	agg, notes, evs := runGeminiStreamDec(t,
		`{"candidates":[{"content":{"parts":[{"functionCall":{"partialArgs":[{"jsonPath":"$.a","numberValue":1}],"willContinue":false}}]}}]}`,
		`{"candidates":[{"finishReason":"STOP","content":{"parts":[]}}]}`,
	)
	if len(toolBlocks(agg.Response())) != 0 {
		t.Fatalf("orphan partialArgs must not create ghost tool or fake {}")
	}
	foundDrop := false
	for _, n := range notes {
		if strings.HasPrefix(n, "dropped ") && strings.Contains(n, "partialArgs") {
			foundDrop = true
		}
	}
	if !foundDrop {
		t.Fatalf("expected dropped orphan partialArgs note, got %v", notes)
	}
	diags := codec.DiagnosticsFromNotes(notes, Name, "anthropic", codec.StageStream)
	if !codec.HasLoss(diags) {
		t.Fatalf("orphan partialArgs drop must report loss: %v", notes)
	}
	assertBlockSequenceWellFormed(t, evs)
}

func TestR42SnakeCaseAndClassicCallsUnchanged(t *testing.T) {
	agg, _, _ := runGeminiStreamDec(t,
		`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"find","partial_args":[{"json_path":"$.city","string_value":"Ro","will_continue":true}],"will_continue":true}}]}}]}`,
		`{"candidates":[{"content":{"parts":[{"functionCall":{"partial_args":[{"json_path":"$.city","string_value":"me","will_continue":false}],"will_continue":false}}]}}]}`,
		`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"ping"}}]}}]}`,
		`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"add","args":{"x":2}}}]}}]}`,
		`{"candidates":[{"finishReason":"STOP","content":{"parts":[]}}]}`,
	)
	tbs := toolBlocks(agg.Response())
	if len(tbs) != 3 {
		t.Fatalf("want 3 tool blocks, got %d: %+v", len(tbs), agg.Response().Content)
	}
	if tbs[0].ToolUse.Input != `{"city":"Rome"}` {
		t.Fatalf("snake_case assembled = %q", tbs[0].ToolUse.Input)
	}
	if tbs[1].ToolUse.Name != "ping" || tbs[2].ToolUse.Input != `{"x":2}` {
		t.Fatalf("classic calls altered: %+v", tbs)
	}
}
