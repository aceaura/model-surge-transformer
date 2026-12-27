package gemini

import (
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestTextCursorResetsAcrossThoughtAndToolSegments(t *testing.T) {
	run := func(frames ...string) []ir.Event {
		d := newStreamDecoder()
		var all []ir.Event
		for _, f := range frames {
			evs, err := d.Feed("", f)
			if err != nil {
				t.Fatalf("Feed: %v", err)
			}
			all = append(all, evs...)
		}
		all = append(all, d.Finish()...)
		return all
	}

	// E5c: text("Hello") -> thought("hmm") -> text("Hello") 应为两段独立文本块
	e5c := run(
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"Hello"}]}}]}`,
		`{"candidates":[{"content":{"role":"model","parts":[{"thought":true,"text":"hmm"}]}}]}`,
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"Hello"}]},"finishReason":"STOP"}]}`,
	)
	var texts []string
	cur := map[int]*string{}
	var order []int
	for _, e := range e5c {
		if e.Type == ir.EvBlockStart && e.Block != nil && e.Block.Type == ir.BlockText {
			s := ""
			cur[e.Index] = &s
			order = append(order, e.Index)
		}
		if e.Type == ir.EvTextDelta {
			if p, ok := cur[e.Index]; ok {
				*p += e.Text
			}
		}
	}
	for _, idx := range order {
		texts = append(texts, *cur[idx])
	}
	if len(texts) != 2 || texts[0] != "Hello" || texts[1] != "Hello" {
		t.Fatalf("E5c text segments = %v, want [Hello Hello]", texts)
	}

	// E5d: text("Hello world") -> functionCall -> text("Hello") 不被回退分支吞掉
	e5d := run(
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"Hello world"}]}}]}`,
		`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"f","args":{"a":1}}}]}}]}`,
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"Hello"}]},"finishReason":"STOP"}]}`,
	)
	var lastText string
	lastIdx := -1
	for _, e := range e5d {
		if e.Type == ir.EvBlockStart && e.Block != nil && e.Block.Type == ir.BlockText {
			lastIdx = e.Index
			lastText = ""
		}
		if e.Type == ir.EvTextDelta && e.Index == lastIdx && lastIdx != -1 {
			lastText += e.Text
		}
	}
	if lastText != "Hello" {
		t.Fatalf("E5d second text segment = %q, want Hello", lastText)
	}

	// P5b: 第二段文本带前段前缀但属于新段，不能被截成尾巴
	p5b := run(
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"The result is "}]}}]}`,
		`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"calc","args":{"x":1}}}]}}]}`,
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"The result is 42"}]},"finishReason":"STOP"}]}`,
	)
	lastIdx = -1
	lastText = ""
	for _, e := range p5b {
		if e.Type == ir.EvBlockStart && e.Block != nil && e.Block.Type == ir.BlockText {
			lastIdx = e.Index
			lastText = ""
		}
		if e.Type == ir.EvTextDelta && e.Index == lastIdx && lastIdx != -1 {
			lastText += e.Text
		}
	}
	if lastText != "The result is 42" {
		t.Fatalf("P5b second text segment = %q, want full The result is 42", lastText)
	}

	// 同一段连续累计帧仍然压缩：只输出一个块，文本为完整累计结果
	cum := run(
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"Hello"}]}}]}`,
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"Hello wor"}]}}]}`,
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"Hello world"}]}}]}`,
	)
	cumBlocks := 0
	cumText := ""
	for _, e := range cum {
		if e.Type == ir.EvBlockStart && e.Block != nil && e.Block.Type == ir.BlockText {
			cumBlocks++
		}
		if e.Type == ir.EvTextDelta {
			cumText += e.Text
		}
	}
	if cumBlocks != 1 || cumText != "Hello world" {
		t.Fatalf("cumulative compression broken: blocks=%d text=%q", cumBlocks, cumText)
	}
}
