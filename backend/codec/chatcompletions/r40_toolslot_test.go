package chatcompletions

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR40SplitNameWaitsForArgsAndConcatenates(t *testing.T) {
	d := newStreamDecoder()
	var agg ir.Aggregator
	feed := func(raw string) []ir.Event {
		t.Helper()
		evs, err := d.Feed("", raw)
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range evs {
			agg.Add(ev)
		}
		return evs
	}
	chunk := func(call string) string {
		return `{"id":"c1","model":"m","choices":[{"index":0,"delta":{"tool_calls":[` + call + `]}}]}`
	}

	// 首段半名不带参数：不提前宣告半名 get_。
	evs := feed(chunk(`{"index":0,"id":"call_1","type":"function","function":{"name":"get_"}}`))
	for _, ev := range evs {
		if ev.Type == ir.EvBlockStart {
			t.Fatalf("半名阶段不得提前开块: %+v", evs)
		}
	}
	// 名字第二段到齐但仍无参数：继续缓冲，不抢发。
	evs = feed(chunk(`{"index":0,"function":{"name":"weather"}}`))
	for _, ev := range evs {
		if ev.Type == ir.EvBlockStart {
			t.Fatalf("无参数缓冲前不必宣告: %+v", evs)
		}
	}
	// 首段参数到达：以完整拼接名 get_weather 宣告并放出参数。
	evs = feed(chunk(`{"index":0,"function":{"arguments":"{\"city\":\"Par"}}`))
	var started bool
	for _, ev := range evs {
		if ev.Type == ir.EvBlockStart {
			started = true
			if ev.Block.ToolUse.Name != "get_weather" || ev.Block.ToolUse.ID != "call_1" {
				t.Fatalf("开块名字未拼全: %+v", ev.Block.ToolUse)
			}
		}
	}
	if !started {
		t.Fatalf("首段参数到达后应宣告: %+v", evs)
	}
	// 宣告后上游再重发全名不得重复拼进名字或改写已开块。
	feed(chunk(`{"index":0,"function":{"name":"get_weather","arguments":"is\"}"}}`))
	feed(`{"id":"c1","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`)
	feed("[DONE]")
	for _, ev := range d.Finish() {
		agg.Add(ev)
	}

	var calls []*ir.ToolUse
	for _, b := range agg.Response().Content {
		if b.ToolUse != nil {
			calls = append(calls, b.ToolUse)
		}
	}
	if len(calls) != 1 || calls[0].Name != "get_weather" || calls[0].Input != `{"city":"Paris"}` || calls[0].ID != "call_1" {
		t.Fatalf("拼接结果不对: %+v", calls)
	}
	assertChatNoLoss(t, d.Notes())
}

func TestR40PureNameCallAnnouncedAtClose(t *testing.T) {
	resp, notes := decodeStream(t,
		`{"id":"c","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_ping0","type":"function","function":{"name":"ping"}}]}}]}`,
		`{"id":"c","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		doneSentinel,
	)
	tools := toolBlocks(resp)
	if len(tools) != 1 || tools[0].ToolUse.Name != "ping" || tools[0].ToolUse.ID != "call_ping0" {
		t.Fatalf("纯名字零参数调用应在收尾兜底宣告: %+v", tools)
	}
	assertChatNoLoss(t, notes)
}

func TestR40OmittedIndexCollisionRemapsWithoutClobbering(t *testing.T) {
	d := newStreamDecoder()
	var agg ir.Aggregator
	feed := func(raw string) {
		t.Helper()
		evs, err := d.Feed("", raw)
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range evs {
			agg.Add(ev)
		}
	}
	// 三次到达都是单元素 tool_calls（数组下标 0）且全部漏 index：
	// A 首片 → B 首片撞 pos=0 分新槽 → A 带 id 续片 → B 无 id 续片沿 omittedToolKeys 找 B。
	feed(`{"id":"c","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_AAAA","type":"function","function":{"name":"alpha","arguments":"{\"a\":"}}]}}]}`)
	feed(`{"id":"c","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_BBBB","type":"function","function":{"name":"beta","arguments":"{\"b\":"}}]}}]}`)
	feed(`{"id":"c","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_AAAA","function":{"arguments":"1}"}}]}}]}`)
	feed(`{"id":"c","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"function":{"arguments":"2}"}}]}}]}`)
	feed(`{"id":"c","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`)
	feed(doneSentinel)
	for _, ev := range d.Finish() {
		agg.Add(ev)
	}

	tools := toolBlocks(agg.Response())
	if len(tools) != 2 {
		t.Fatalf("应拆成两次独立调用: %+v", tools)
	}
	byID := map[string]*ir.ToolUse{}
	for _, b := range tools {
		byID[b.ToolUse.ID] = b.ToolUse
	}
	a, b := byID["call_AAAA"], byID["call_BBBB"]
	if a == nil || a.Name != "alpha" || a.Input != `{"a":1}` {
		t.Fatalf("A 调用被串扰: %+v", a)
	}
	if b == nil || b.Name != "beta" || b.Input != `{"b":2}` {
		t.Fatalf("B 调用未沿位置映射找回: %+v", b)
	}
	notes := d.Notes()
	if !anyNoteHas(notes, "rewrote tool call slot position") {
		t.Fatalf("位置重映射应记 rewrote 说明: %v", notes)
	}
	assertChatNoLoss(t, notes)
}

func TestR40OmittedIndexNoIDBackToBackCompleteCallsSplit(t *testing.T) {
	resp, notes := decodeStream(t,
		`{"id":"c","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"type":"function","function":{"name":"ping","arguments":"{\"x\":1}"}}]}}]}`,
		`{"id":"c","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"type":"function","function":{"name":"pong","arguments":"{\"y\":2}"}}]}}]}`,
		`{"id":"c","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		doneSentinel,
	)
	tools := toolBlocks(resp)
	if len(tools) != 2 || tools[0].ToolUse.Name != "ping" || tools[1].ToolUse.Name != "pong" {
		t.Fatalf("漏 index/id 紧接两次完整调用应各自成块: %+v", tools)
	}
	if tools[0].ToolUse.Input != `{"x":1}` || tools[1].ToolUse.Input != `{"y":2}` {
		t.Fatalf("两次入参串了: %+v", tools)
	}
	if !strings.Contains(strings.Join(notes, "|"), "rewrote tool call slot position") {
		t.Fatalf("缺重映射说明: %v", notes)
	}
	assertChatNoLoss(t, notes)
}

func TestR40ExplicitIndexReuseRecordsLosslessRemapNote(t *testing.T) {
	_, notes := decodeStream(t,
		`{"id":"c","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_one1","type":"function","function":{"name":"f","arguments":"{}"}}]}}]}`,
		`{"id":"c","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_two2","type":"function","function":{"name":"g","arguments":"{}"}}]}}]}`,
		`{"id":"c","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		doneSentinel,
	)
	assertChatNoLoss(t, notes)
	if !anyNoteHas(notes, "rewrote tool call slot position") {
		t.Fatalf("显式 index 撞槽分新槽应记 rewrote: %v", notes)
	}
}

func assertChatNoLoss(t *testing.T, notes []string) {
	t.Helper()
	diags := codec.DiagnosticsFromNotes(notes, "chat_completions", "anthropic", codec.StageStream)
	if codec.HasLoss(diags) {
		t.Fatalf("槽位缓冲与重映射应为无损: notes=%v diags=%+v", notes, diags)
	}
}
