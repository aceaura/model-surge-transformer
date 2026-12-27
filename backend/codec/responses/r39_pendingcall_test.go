package responses

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func toolCallsOf(resp *ir.Response) []*ir.ToolUse {
	var out []*ir.ToolUse
	for _, b := range resp.Content {
		if b.Type == ir.BlockToolUse && b.ToolUse != nil {
			out = append(out, b.ToolUse)
		}
	}
	return out
}

func assertNoLossNotes(t *testing.T, notes []string) {
	t.Helper()
	diags := codec.DiagnosticsFromNotes(notes, "responses", "anthropic", codec.StageStream)
	if codec.HasLoss(diags) {
		t.Fatalf("缓冲/身份改写应为无损, 实得 loss notes=%v diags=%+v", notes, diags)
	}
}

func TestR39EarlyDeltaBuffersUntilAdded(t *testing.T) {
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

	evs := feed(`{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc_early1","delta":"{\"pattern\":"}`)
	for _, ev := range evs {
		if ev.Type == ir.EvBlockStart || ev.Type == ir.EvToolInput {
			t.Fatalf("早到 delta 不应开无名块或直发参数: %+v", evs)
		}
	}

	// added 补齐身份后开块并冲洗缓冲前缀。
	evs = feed(`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_early1","call_id":"call_realEarly","name":"grep","arguments":""}}`)
	var sawStart, sawInput bool
	for _, ev := range evs {
		if ev.Type == ir.EvBlockStart {
			sawStart = true
			if ev.Block.ToolUse.ID != "call_realEarly" || ev.Block.ToolUse.Name != "grep" || ev.Block.ToolUse.ItemID != "fc_early1" {
				t.Fatalf("开块身份不对: %+v", ev.Block.ToolUse)
			}
		}
		if ev.Type == ir.EvToolInput {
			sawInput = true
			if ev.Text != `{"pattern":` {
				t.Fatalf("冲洗的缓冲文本不对: %q", ev.Text)
			}
		}
	}
	if !sawStart || !sawInput {
		t.Fatalf("added 后未开块冲洗: %+v", evs)
	}

	feed(`{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc_early1","delta":"\"TODO\"}"}`)
	feed(`{"type":"response.function_call_arguments.done","output_index":0,"item_id":"fc_early1","arguments":"{\"pattern\":\"TODO\"}"}`)
	feed(`{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_early1","call_id":"call_realEarly","name":"grep","arguments":"{\"pattern\":\"TODO\"}"}}`)
	feed(`{"type":"response.completed","response":{"id":"r1","status":"completed"}}`)

	calls := toolCallsOf(agg.Response())
	if len(calls) != 1 || calls[0].ID != "call_realEarly" || calls[0].Name != "grep" || calls[0].Input != `{"pattern":"TODO"}` {
		t.Fatalf("聚合工具调用不对: %+v", calls)
	}
	assertNoLossNotes(t, d.Notes())
}

func TestR39EarlyDeltaItemIDSecondaryIndexRehomesSlot(t *testing.T) {
	resp, notes := feedEvents(t,
		`{"type":"response.function_call_arguments.delta","output_index":7,"item_id":"fc_move","delta":"{\"a\":1}"}`,
		`{"type":"response.output_item.added","output_index":2,"item":{"type":"function_call","id":"fc_move","call_id":"call_moveXYZ","name":"f"}}`,
		`{"type":"response.output_item.done","output_index":2,"item":{"type":"function_call","id":"fc_move","call_id":"call_moveXYZ","name":"f","arguments":"{\"a\":1}"}}`,
		`{"type":"response.completed","response":{"id":"r1","status":"completed"}}`,
	)
	calls := toolCallsOf(resp)
	if len(calls) != 1 || calls[0].ID != "call_moveXYZ" || calls[0].Name != "f" || calls[0].Input != `{"a":1}` {
		t.Fatalf("item_id 二级索引回迁失败: %+v notes=%v", calls, notes)
	}
	assertNoLossNotes(t, notes)
}

func TestR39EarlyPartDoneThenAddedFlushesOnce(t *testing.T) {
	resp, notes := feedEvents(t,
		`{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc_pd","delta":"{\"x\":"}`,
		`{"type":"response.function_call_arguments.done","output_index":0,"item_id":"fc_pd","arguments":"{\"x\":1}"}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_pd","call_id":"call_pdXYZ","name":"calc"}}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_pd","call_id":"call_pdXYZ","name":"calc","arguments":"{\"x\":1}"}}`,
		`{"type":"response.completed","response":{"id":"r1","status":"completed"}}`,
	)
	calls := toolCallsOf(resp)
	if len(calls) != 1 || calls[0].Input != `{"x":1}` || calls[0].Name != "calc" {
		t.Fatalf("part done 早到合并错误: %+v notes=%v", calls, notes)
	}
	assertNoLossNotes(t, notes)
}

func TestR39CustomEarlyDeltaThenItemDoneOnly(t *testing.T) {
	resp, notes := feedEvents(t,
		`{"type":"response.custom_tool_call_input.delta","output_index":0,"item_id":"ctc_1","delta":"*** Begin"}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"custom_tool_call","id":"ctc_1","call_id":"call_ctcXYZ","name":"apply_patch","input":"*** Begin Patch\n*** End"}}`,
		`{"type":"response.completed","response":{"id":"r1","status":"completed"}}`,
	)
	calls := toolCallsOf(resp)
	if len(calls) != 1 || calls[0].Kind != ir.ToolCustom || calls[0].Name != "apply_patch" ||
		!strings.HasPrefix(calls[0].InputText, "*** Begin Patch") {
		t.Fatalf("custom 早到 delta + item.done 无 added 落地失败: %+v notes=%v", calls, notes)
	}
	assertNoLossNotes(t, notes)
}

func TestR39DoneCallIDConflictDropsSuffixLosslessNote(t *testing.T) {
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
	feed(`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_a","call_id":"call_AAAA","name":"f"}}`)
	feed(`{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc_a","delta":"{\"a\":"}`)
	evs := feed(`{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_a","call_id":"call_BBBB","name":"f","arguments":"{\"b\":999}"}}`)
	for _, ev := range evs {
		if ev.Type == ir.EvToolInput {
			t.Fatalf("冲突 call_id 的 done 不应追加后缀: %+v", ev)
		}
	}
	calls := toolCallsOf(agg.Response())
	if len(calls) != 1 || calls[0].ID != "call_AAAA" || calls[0].Input != `{"a":` {
		t.Fatalf("冲突后应保留开块身份与已发前缀: %+v", calls)
	}
	notes := d.Notes()
	foundRewrote := false
	for _, n := range notes {
		if strings.HasPrefix(n, "rewrote tool input") {
			foundRewrote = true
		}
	}
	if !foundRewrote {
		t.Fatalf("缺 rewrote 冲突注记: %v", notes)
	}
	assertNoLossNotes(t, notes)
}

func TestR39ConflictingPendingItemIDDropsLaterSuffix(t *testing.T) {
	d := newStreamDecoder()
	feed := func(raw string) {
		t.Helper()
		if _, err := d.Feed("", raw); err != nil {
			t.Fatal(err)
		}
	}
	feed(`{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc_one","delta":"{\"a\":1}"}`)
	feed(`{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc_two","delta":"EVIL"}`)
	feed(`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_one","call_id":"call_ONE","name":"f"}}`)
	feed(`{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_one","call_id":"call_ONE","name":"f","arguments":"{\"a\":1}"}}`)
	feed(`{"type":"response.completed","response":{"id":"r1","status":"completed"}}`)
	notes := d.Notes()
	assertNoLossNotes(t, notes)
	foundRewrote := false
	for _, n := range notes {
		if strings.HasPrefix(n, "rewrote tool input") {
			foundRewrote = true
		}
	}
	if !foundRewrote {
		t.Fatalf("缓冲内 item_id 冲突应记 rewrote: %v", notes)
	}
}

func TestR39OrphanPendingDroppedAtCloseWithLossNote(t *testing.T) {
	d := newStreamDecoder()
	var agg ir.Aggregator
	for _, raw := range []string{
		`{"type":"response.function_call_arguments.delta","output_index":3,"item_id":"fc_lost","delta":"{\"never\":true}"}`,
		`{"type":"response.completed","response":{"id":"r1","status":"completed"}}`,
	} {
		evs, err := d.Feed("", raw)
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range evs {
			agg.Add(ev)
			if ev.Type == ir.EvBlockStart {
				t.Fatalf("孤儿早到缓冲不得开无名块: %+v", ev)
			}
		}
	}
	if len(toolCallsOf(agg.Response())) != 0 {
		t.Fatalf("不应产生孤儿工具调用: %+v", agg.Response().Content)
	}
	notes := d.Notes()
	diags := codec.DiagnosticsFromNotes(notes, "responses", "anthropic", codec.StageStream)
	if !codec.HasLoss(diags) {
		t.Fatalf("整段缓冲被弃应记 dropped 有损: %v", notes)
	}
	foundDropped := false
	for _, n := range notes {
		if strings.HasPrefix(n, "dropped buffered tool arguments") {
			foundDropped = true
		}
	}
	if !foundDropped {
		t.Fatalf("缺 dropped buffered tool arguments 注记: %v", notes)
	}
}
