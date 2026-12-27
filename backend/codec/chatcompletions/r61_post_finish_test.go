package chatcompletions_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func feedChatR61(t *testing.T, chunks []string) ([]ir.Event, []string) {
	t.Helper()
	oc, ok := codec.Outbound(codec.ProtocolChatCompletions)
	if !ok {
		t.Fatal("chat outbound missing")
	}
	sd := oc.NewStreamDecoder()
	var all []ir.Event
	for _, c := range chunks {
		evs, err := sd.Feed("", c)
		if err != nil {
			t.Fatalf("Feed error: %v", err)
		}
		all = append(all, evs...)
	}
	all = append(all, sd.Finish()...)
	ni, ok := sd.(interface{ Notes() []string })
	if !ok {
		t.Fatal("chat stream decoder missing Notes()")
	}
	return all, ni.Notes()
}

func TestR61PostFinishDeltasIgnoredAndUsageKept(t *testing.T) {
	chunks := []string{
		`{"id":"chatcmpl-1","object":"chat.completion.chunk","model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant","content":"real"}}]}`,
		`{"id":"chatcmpl-1","object":"chat.completion.chunk","model":"gpt-4o","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		// 迟到增量：不得再产生 EvTextDelta / 新开块
		`{"id":"chatcmpl-1","object":"chat.completion.chunk","model":"gpt-4o","choices":[{"index":0,"delta":{"content":"LATE_TEXT"}}]}`,
		`{"id":"chatcmpl-1","object":"chat.completion.chunk","model":"gpt-4o","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_late","type":"function","function":{"name":"late_fn","arguments":"{}"}}]}}]}`,
		// 重复停因：不得把 end_turn 改成 tool_calls
		`{"id":"chatcmpl-1","object":"chat.completion.chunk","model":"gpt-4o","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		// 合法尾随 usage-only 帧（choices 为空）：usage 仍须吸收
		`{"id":"chatcmpl-1","object":"chat.completion.chunk","model":"gpt-4o","choices":[],"usage":{"prompt_tokens":5,"completion_tokens":3,"total_tokens":8}}`,
		`[DONE]`,
	}
	evs, notes := feedChatR61(t, chunks)

	open := map[int]bool{}
	var text string
	var stopReason ir.StopReason
	var usage *ir.Usage
	for _, ev := range evs {
		switch ev.Type {
		case ir.EvBlockStart:
			if open[ev.Index] {
				t.Fatalf("block %d opened twice: %+v", ev.Index, ev)
			}
			open[ev.Index] = true
		case ir.EvTextDelta:
			if !open[ev.Index] {
				t.Fatalf("orphan EvTextDelta on closed/unopened index %d: %+v", ev.Index, ev)
			}
			text += ev.Text
		case ir.EvToolInput, ir.EvThinkingDelta:
			if !open[ev.Index] {
				t.Fatalf("orphan delta on closed index %d: %+v", ev.Index, ev)
			}
		case ir.EvBlockStop:
			if !open[ev.Index] {
				t.Fatalf("EvBlockStop for non-open index %d", ev.Index)
			}
			delete(open, ev.Index)
		case ir.EvMessageDelta:
			stopReason = ev.StopReason
			usage = ev.Usage
		}
	}
	if text != "real" {
		t.Fatalf("expected text %q, got %q", "real", text)
	}
	if stopReason != ir.StopEndTurn {
		t.Fatalf("stop reason overwritten by late finish_reason: got %q", stopReason)
	}
	if usage == nil || usage.InputTokens != 5 || usage.OutputTokens != 3 {
		t.Fatalf("trailing usage-only chunk not absorbed: %+v", usage)
	}
	foundNote := false
	for _, n := range notes {
		if strings.Contains(n, "after finish_reason") {
			foundNote = true
		}
	}
	if !foundNote {
		t.Fatalf("expected loss note for dropped post-finish deltas, got %v", notes)
	}
}

func TestR61ContentInFinishChunkKeptAndEmptyTailNotNoted(t *testing.T) {
	chunks := []string{
		`{"id":"c1","choices":[{"index":0,"delta":{"role":"assistant"}}]}`,
		`{"id":"c1","choices":[{"index":0,"delta":{"content":"last"},"finish_reason":"stop"}]}`,
		// 部分实现尾随一个空 delta 的 choice 帧（非 usage-only），不应误报丢弃
		`{"id":"c1","choices":[{"index":0,"delta":{},"finish_reason":null}]}`,
		`{"id":"c1","choices":[],"usage":{"prompt_tokens":2,"completion_tokens":1}}`,
		`[DONE]`,
	}
	evs, notes := feedChatR61(t, chunks)
	var text string
	for _, ev := range evs {
		if ev.Type == ir.EvTextDelta {
			text += ev.Text
		}
	}
	if text != "last" {
		t.Fatalf("content inside finish chunk was lost: %q", text)
	}
	for _, n := range notes {
		if strings.Contains(n, "after finish_reason") {
			t.Fatalf("false positive post-finish note for empty tail: %v", notes)
		}
	}
}
