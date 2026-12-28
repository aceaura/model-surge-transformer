// Placement: backend/codec/anthropic/r359eb_deferred_thinking_order_test.go
// Package: anthropic (internal package test; uses unexported newStreamEncoder)
// Lane B (W35): foreign-signature thinking block followed by another block must
// keep the Anthropic content-block lifecycle sequential (no overlap / dropped stop).
package anthropic

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// r359eb 把一串 IR 事件喂给 anthropic 流式编码器，返回解析后的 SSE 帧序列。
// 与生产路径一致：bridge 对每个解码出的 IR 事件调用 encoder.Encode，收尾调用 Finish。
func r359eb(t *testing.T, evs []ir.Event) []map[string]any {
	t.Helper()
	enc := newStreamEncoder()
	var frames []string
	feed := func(list [][]byte) {
		for _, f := range list {
			frames = append(frames, string(f))
		}
	}
	for _, ev := range evs {
		out, err := enc.Encode(ev)
		if err != nil {
			t.Fatalf("Encode %v: %v", ev.Type, err)
		}
		feed(out)
	}
	feed(enc.Finish())
	var parsed []map[string]any
	for _, f := range frames {
		for _, line := range strings.Split(f, "\n") {
			if strings.HasPrefix(line, "data: ") {
				var m map[string]any
				if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &m); err != nil {
					t.Fatalf("bad SSE data %q: %v", line, err)
				}
				parsed = append(parsed, m)
			}
		}
	}
	return parsed
}

// r359ebAssertSequential 校验 anthropic content_block 生命周期严格顺序、不重叠：
// 任一 content_block_start 到来时不得有尚未闭合的块；content_block_stop 必须
// 闭合当前打开的块；收尾时所有块都已闭合。这正是 Anthropic 流式协议的块模型。
func r359ebAssertSequential(t *testing.T, parsed []map[string]any) {
	t.Helper()
	open := -1
	var seq []string
	for _, m := range parsed {
		typ, _ := m["type"].(string)
		switch typ {
		case "content_block_start":
			idx := int(m["index"].(float64))
			seq = append(seq, "start"+strconv.Itoa(idx))
			if open != -1 {
				t.Fatalf("content_block_start idx=%d 到来时 idx=%d 仍未闭合（块重叠）\n序列: %s",
					idx, open, strings.Join(seq, " "))
			}
			open = idx
		case "content_block_stop":
			idx := int(m["index"].(float64))
			seq = append(seq, "stop"+strconv.Itoa(idx))
			if open != idx {
				t.Fatalf("content_block_stop idx=%d 与当前打开块 idx=%d 不符（stop 乱序/丢失）\n序列: %s",
					idx, open, strings.Join(seq, " "))
			}
			open = -1
		}
	}
	if open != -1 {
		t.Fatalf("收尾仍有未闭合块 idx=%d\n序列: %s", open, strings.Join(seq, " "))
	}
}

// TestR359EBForeignThinkingThenTextSequential 投影路径：异族签名 thinking 块（有正文）
// 紧随一个 text 块。thinking 块必须在其自身 stop 处闭合，下一个 text 块才能开启。
// 缺陷：encodeDelta 通用开块后残留 deferredThinking 条目，EvBlockStop 误判为纯壳丢弃，
// 导致 thinking 块的 stop 被吞、text 块提前开启（块重叠），stop 索引乱序（1 先于 0）。
func TestR359EBForeignThinkingThenTextSequential(t *testing.T) {
	resp := &ir.Response{
		ID: "msg_r359eb", Model: "gemini-3-pro", StopReason: ir.StopEndTurn,
		Content: []ir.Block{
			{Type: ir.BlockThinking, Thinking: &ir.Thinking{
				Text: "let me think out loud", Signature: "c2ln", SignatureFrom: "gemini",
			}},
			{Type: ir.BlockText, Text: "done"},
		},
	}
	parsed := r359eb(t, ir.ResponseEvents(resp))
	r359ebAssertSequential(t, parsed)
}

// TestR359EBTrueStreamForeignThinkingThenTextSequential 真流式路径：异族 thinking 骨架
// （空签名）+ thinking_delta 正文，再跟 text 块。同样要求块严格顺序、不重叠。
func TestR359EBTrueStreamForeignThinkingThenTextSequential(t *testing.T) {
	evs := []ir.Event{
		{Type: ir.EvMessageStart, MessageID: "msg_r359eb_ts", Model: "m"},
		{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockThinking,
			Thinking: &ir.Thinking{SignatureFrom: "gemini"}}},
		{Type: ir.EvThinkingDelta, Index: 0, Text: "let me think"},
		{Type: ir.EvBlockStop, Index: 0},
		{Type: ir.EvBlockStart, Index: 1, Block: &ir.Block{Type: ir.BlockText}},
		{Type: ir.EvTextDelta, Index: 1, Text: "done"},
		{Type: ir.EvBlockStop, Index: 1},
		{Type: ir.EvMessageDelta, StopReason: ir.StopEndTurn},
		{Type: ir.EvMessageStop},
	}
	parsed := r359eb(t, evs)
	r359ebAssertSequential(t, parsed)
}

// TestR359EBControlPlainTextSequential 对照组：两个普通 text 块（无异族 thinking），
// 块生命周期本就严格顺序。修复前后都应 PASS，证明断言具判别力且缺陷特属于异族 thinking。
func TestR359EBControlPlainTextSequential(t *testing.T) {
	evs := []ir.Event{
		{Type: ir.EvMessageStart, MessageID: "msg_r359eb_ctl", Model: "m"},
		{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockText}},
		{Type: ir.EvTextDelta, Index: 0, Text: "hello"},
		{Type: ir.EvBlockStop, Index: 0},
		{Type: ir.EvBlockStart, Index: 1, Block: &ir.Block{Type: ir.BlockText}},
		{Type: ir.EvTextDelta, Index: 1, Text: "world"},
		{Type: ir.EvBlockStop, Index: 1},
		{Type: ir.EvMessageDelta, StopReason: ir.StopEndTurn},
		{Type: ir.EvMessageStop},
	}
	parsed := r359eb(t, evs)
	r359ebAssertSequential(t, parsed)
}
