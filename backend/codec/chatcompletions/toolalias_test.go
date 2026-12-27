package chatcompletions

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func runToolAliasStream(t *testing.T, frames []string) (*ir.Response, []ir.Event) {
	t.Helper()
	dec := newStreamDecoder()
	var all []ir.Event
	var agg ir.Aggregator
	for _, raw := range frames {
		evs, err := dec.Feed("", raw)
		if err != nil {
			t.Fatalf("Feed: %v", err)
		}
		all = append(all, evs...)
		for _, ev := range evs {
			agg.Add(ev)
		}
	}
	fin := dec.Finish()
	for _, ev := range fin {
		agg.Add(ev)
	}
	all = append(all, fin...)
	return agg.Response(), all
}

func countToolStartsStops(evs []ir.Event) (int, int, []int) {
	starts, stops := 0, 0
	var startIdx []int
	for _, ev := range evs {
		if ev.Type == ir.EvBlockStart {
			starts++
			startIdx = append(startIdx, ev.Index)
		}
		if ev.Type == ir.EvBlockStop {
			stops++
		}
	}
	return starts, stops, startIdx
}

func TestChatSameToolIDAliasBeforeAnnounceStartsOnce(t *testing.T) {
	resp, evs := runToolAliasStream(t, []string{
		`{"id":"c1","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"ping"}}]}}]}`,
		`{"id":"c1","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_1","function":{}}]}}]}`,
		`{"id":"c1","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
	})
	starts, stops, idxs := countToolStartsStops(evs)
	if starts != 1 || stops != 1 {
		t.Fatalf("expected 1 start / 1 stop, got %d/%d (indices=%v)", starts, stops, idxs)
	}
	var tools []*ir.ToolUse
	for _, b := range resp.Content {
		if b.Type == ir.BlockToolUse && b.ToolUse != nil {
			tools = append(tools, b.ToolUse)
		}
	}
	if len(tools) != 1 || tools[0].Name != "ping" || tools[0].ID != "call_1" {
		t.Fatalf("unexpected tools: %+v", tools)
	}
}

func TestChatSameToolIDAliasBeforeAnnouncePreservesBufferedArgs(t *testing.T) {
	resp, evs := runToolAliasStream(t, []string{
		`{"id":"c1","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"arguments":"{\"a\":"}}]}}]}`,
		`{"id":"c1","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_1","function":{"arguments":"1}"}}]}}]}`,
		`{"id":"c1","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
	})
	starts, stops, _ := countToolStartsStops(evs)
	if starts != 1 || stops != 1 {
		t.Fatalf("expected 1 start / 1 stop, got %d/%d", starts, stops)
	}
	var tools []*ir.ToolUse
	for _, b := range resp.Content {
		if b.Type == ir.BlockToolUse && b.ToolUse != nil {
			tools = append(tools, b.ToolUse)
		}
	}
	if len(tools) != 1 || strings.TrimSpace(tools[0].Input) != `{"a":1}` {
		t.Fatalf("buffered args wiped or wrong: %+v", tools)
	}
}
