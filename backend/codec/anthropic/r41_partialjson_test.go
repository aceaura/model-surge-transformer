package anthropic

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func runAnthStreamEnc(t *testing.T, events ...ir.Event) (string, []string) {
	t.Helper()
	enc := newStreamEncoder()
	var wire strings.Builder
	for _, ev := range events {
		frames, err := enc.Encode(ev)
		if err != nil {
			t.Fatalf("encode %v: %v", ev.Type, err)
		}
		for _, f := range frames {
			wire.Write(f)
		}
	}
	for _, f := range enc.Finish() {
		wire.Write(f)
	}
	return wire.String(), enc.Notes()
}

func TestR41TruncatedPartialJSONPassesRawAndDowngradesStop(t *testing.T) {
	wire, notes := runAnthStreamEnc(t,
		ir.Event{Type: ir.EvMessageStart, MessageID: "m1", Model: "claude"},
		ir.Event{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{
			Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "t1", Name: "f"}}},
		ir.Event{Type: ir.EvToolInput, Index: 0, Text: `{"a":`},
		ir.Event{Type: ir.EvToolInput, Index: 0, Text: `"xyz`},
		ir.Event{Type: ir.EvMessageDelta, StopReason: ir.StopToolUse},
		ir.Event{Type: ir.EvMessageStop},
	)

	// partial_json 逐字拼接，未被补括号或改写。
	var concat string
	for _, line := range strings.Split(wire, "\n") {
		if strings.Contains(line, `"input_json_delta"`) {
			// partial_json 值含引号转义，直接做最简字段抽取核对子串。
			if !strings.Contains(line, `"partial_json":`) {
				t.Fatalf("input_json_delta 缺 partial_json: %s", line)
			}
			idx := strings.Index(line, `"partial_json":"`) + len(`"partial_json":"`)
			rest := line[idx:]
			end := strings.LastIndex(rest, `"`)
			concat += strings.ReplaceAll(rest[:end], `\"`, `"`)
		}
	}
	if concat != `{"a":"xyz` {
		t.Fatalf("partial_json 被改动或补括号: %q", concat)
	}
	if !strings.Contains(wire, `"stop_reason":"max_tokens"`) {
		t.Fatalf("非对象 partial_json 收尾停因未降为 max_tokens:\n%s", wire)
	}
	if strings.Contains(wire, `"stop_reason":"tool_use"`) {
		t.Fatalf("畸形 partial_json 不应保留 tool_use 停因:\n%s", wire)
	}
	if !anyNoteHas(notes, "passed through 1 tool partial_json") ||
		!anyNoteHas(notes, "downgraded stop_reason to max_tokens") {
		t.Fatalf("缺 passed through 或 downgraded 有损注记: %v", notes)
	}
	diags := codec.DiagnosticsFromNotes(notes, "chat_completions", "anthropic", codec.StageStream)
	if !codec.HasLoss(diags) {
		t.Fatalf("partial_json 原文透传与停因降级须报有损: %v", notes)
	}
}

func TestR41NonObjectJSONAccumulationDowngradesStop(t *testing.T) {
	wire, notes := runAnthStreamEnc(t,
		ir.Event{Type: ir.EvMessageStart, MessageID: "m1", Model: "m"},
		ir.Event{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{
			Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "t1", Name: "f"}}},
		ir.Event{Type: ir.EvToolInput, Index: 0, Text: `[1,`},
		ir.Event{Type: ir.EvToolInput, Index: 0, Text: `2]`},
		ir.Event{Type: ir.EvBlockStop, Index: 0},
		ir.Event{Type: ir.EvMessageDelta, StopReason: ir.StopEndTurn, StopSequence: "END"},
		ir.Event{Type: ir.EvMessageStop},
	)
	if !strings.Contains(wire, `"stop_reason":"max_tokens"`) {
		t.Fatalf("非对象 JSON（数组）累计关块也应降为 max_tokens:\n%s", wire)
	}
	// 停因降 max_tokens 时不得再挂 stop_sequence。
	for _, line := range strings.Split(wire, "\n") {
		if strings.Contains(line, `"message_delta"`) && strings.Contains(line, `"stop_sequence":"END"`) {
			t.Fatalf("降停因后仍挂 stop_sequence: %s", line)
		}
	}
	if !anyNoteHas(notes, "downgraded stop_reason to max_tokens") {
		t.Fatalf("缺 downgraded 注记: %v", notes)
	}
}

func TestR41ValidObjectPartialJSONKeepsStopAndSilent(t *testing.T) {
	wire, notes := runAnthStreamEnc(t,
		ir.Event{Type: ir.EvMessageStart, MessageID: "m1", Model: "m"},
		ir.Event{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{
			Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "t1", Name: "f"}}},
		ir.Event{Type: ir.EvToolInput, Index: 0, Text: `{"a":1}`},
		ir.Event{Type: ir.EvBlockStop, Index: 0},
		ir.Event{Type: ir.EvMessageDelta, StopReason: ir.StopToolUse},
		ir.Event{Type: ir.EvMessageStop},
	)
	if !strings.Contains(wire, `"stop_reason":"tool_use"`) {
		t.Fatalf("合法对象入参停因被误改:\n%s", wire)
	}
	for _, n := range notes {
		if strings.HasPrefix(n, "downgraded ") || strings.HasPrefix(n, "passed through ") {
			t.Fatalf("合法入参不应报降级/透传注记: %v", notes)
		}
	}
}

func TestR41ErrorAfterPartialJSONEndsWithErrorNoBracketRepair(t *testing.T) {
	enc := newStreamEncoder()
	feed := func(ev ir.Event) []string {
		frames, err := enc.Encode(ev)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, f := range frames {
			out = append(out, string(f))
		}
		return out
	}
	feed(ir.Event{Type: ir.EvMessageStart, MessageID: "m1", Model: "m"})
	feed(ir.Event{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{
		Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "t1", Name: "f"}}})
	feed(ir.Event{Type: ir.EvToolInput, Index: 0, Text: `{"a":`})
	tail := feed(ir.Event{Type: ir.EvError, Err: ir.NewError(ir.ErrUpstream, 502, "up", "upstream stream broke")})
	joined := strings.Join(tail, "\n")
	if !strings.Contains(joined, `"type":"error"`) || strings.Contains(joined, `"message_stop"`) {
		t.Fatalf("流错应以错误帧终止且不补 message_stop:\n%s", joined)
	}
	if strings.Contains(joined, `"partial_json"`) {
		t.Fatalf("流错收尾不得补发括号 partial_json:\n%s", joined)
	}
}
