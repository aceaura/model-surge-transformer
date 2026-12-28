package codec_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/bridge"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r290taChatChunk(delta string, finish string) string {
	fin := "null"
	if finish != "" {
		fin = `"` + finish + `"`
	}
	return fmt.Sprintf(`{"id":"chatcmpl-R290TA","object":"chat.completion.chunk","created":1767225600,"model":"gpt-4.1","choices":[{"index":0,"delta":%s,"finish_reason":%s}]}`, delta, fin)
}

func r290taDecodeChatStream(t *testing.T, chunks []string) []ir.Event {
	t.Helper()
	oc, ok := codec.Outbound("chat_completions")
	if !ok {
		t.Fatal("chat_completions outbound missing")
	}
	dec := oc.NewStreamDecoder()
	var evs []ir.Event
	for _, c := range chunks {
		out, err := dec.Feed("", c)
		if err != nil {
			t.Fatalf("chat stream Feed: %v (%s)", err, c)
		}
		evs = append(evs, out...)
	}
	evs = append(evs, dec.Finish()...)
	return evs
}

func r290taBridgeToAnthropic(t *testing.T, evs []ir.Event) string {
	t.Helper()
	ic, ok := codec.Inbound("anthropic")
	if !ok {
		t.Fatal("anthropic inbound missing")
	}
	enc := ic.NewStreamEncoder(&ir.Request{Model: "gpt-4.1", Stream: true})
	var sb strings.Builder
	writeFrames := func(frames [][]byte) {
		for _, f := range frames {
			sb.Write(f)
			if !strings.HasSuffix(string(f), "\n") {
				sb.WriteByte('\n')
			}
		}
	}
	for _, ev := range evs {
		frames, err := enc.Encode(ev)
		if err != nil {
			t.Fatalf("anthropic stream encode: %v", err)
		}
		writeFrames(frames)
	}
	writeFrames(enc.Finish())
	return sb.String()
}

func r290taTextToolTextChunks() []string {
	return []string{
		r290taChatChunk(`{"role":"assistant","content":"Before tool"}`, ""),
		r290taChatChunk(`{"tool_calls":[{"index":0,"id":"callWx9kLm2pQ7","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"SF\"}"}}]}`, ""),
		r290taChatChunk(`{"content":"After tool"}`, ""),
		r290taChatChunk(`{}`, "tool_calls"),
	}
}

func TestR290TAChatTextAfterToolOpensNewIRBlock(t *testing.T) {
	evs := r290taDecodeChatStream(t, r290taTextToolTextChunks())
	agg := &bridge.Aggregate{}
	agg.AddAll(evs)
	resp := agg.Response()
	if resp == nil {
		t.Fatal("aggregated response is nil")
	}
	if len(resp.Content) != 3 {
		t.Fatalf("want 3 blocks (text, tool_use, text), got %d: %+v", len(resp.Content), resp.Content)
	}
	if resp.Content[0].Type != ir.BlockText || resp.Content[0].Text != "Before tool" {
		t.Fatalf("block[0] = %+v, want text 'Before tool'", resp.Content[0])
	}
	b1 := resp.Content[1]
	if b1.Type != ir.BlockToolUse || b1.ToolUse == nil || b1.ToolUse.ID != "callWx9kLm2pQ7" || b1.ToolUse.Name != "get_weather" {
		t.Fatalf("block[1] = %+v, want tool_use callWx9kLm2pQ7 get_weather", b1)
	}
	if resp.Content[2].Type != ir.BlockText || resp.Content[2].Text != "After tool" {
		t.Fatalf("block[2] = %+v, want text 'After tool'", resp.Content[2])
	}
}

func TestR290TAAnthropicStreamBlocksDoNotOverlapAcrossTool(t *testing.T) {
	evs := r290taDecodeChatStream(t, r290taTextToolTextChunks())
	sse := r290taBridgeToAnthropic(t, evs)

	sc := codec.NewFrameScanner(strings.NewReader(sse))
	open := map[int]bool{}
	starts, stops := 0, 0
	var texts []string
	textBuf := map[int]string{}
	for sc.Scan() {
		f := sc.Frame()
		var payload struct {
			Type  string `json:"type"`
			Index int    `json:"index"`
			Delta struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"delta"`
		}
		if err := json.Unmarshal([]byte(f.Data), &payload); err != nil {
			continue
		}
		switch payload.Type {
		case "content_block_start":
			if open[payload.Index] {
				t.Fatalf("content_block_start index %d while still open: %s", payload.Index, sse)
			}
			for idx, isOpen := range open {
				if isOpen {
					t.Fatalf("content_block_start index %d emitted while block %d still open (lifecycle overlap):\n%s", payload.Index, idx, sse)
				}
			}
			open[payload.Index] = true
			starts++
		case "content_block_delta":
			if !open[payload.Index] {
				t.Fatalf("delta for closed/unopened block %d:\n%s", payload.Index, sse)
			}
			if payload.Delta.Type == "text_delta" {
				textBuf[payload.Index] += payload.Delta.Text
			}
		case "content_block_stop":
			if !open[payload.Index] {
				t.Fatalf("duplicate/unmatched content_block_stop index %d", payload.Index)
			}
			delete(open, payload.Index)
			stops++
		}
	}
	if len(open) != 0 {
		t.Fatalf("unclosed blocks at end: %v\n%s", open, sse)
	}
	if starts != 3 || stops != 3 {
		t.Fatalf("want 3 content_block_start and 3 content_block_stop, got %d/%d:\n%s", starts, stops, sse)
	}
	for i := 0; i < starts; i++ {
		if s, ok := textBuf[i]; ok {
			texts = append(texts, s)
		}
	}
	if strings.Join(texts, "|") != "Before tool|After tool" {
		t.Fatalf("text block contents = %v, want [Before tool After tool]", texts)
	}
}

func TestR290TAPositiveChatTextThenToolSingleBoundary(t *testing.T) {
	chunks := []string{
		r290taChatChunk(`{"role":"assistant","content":"Only before"}`, ""),
		r290taChatChunk(`{"tool_calls":[{"index":0,"id":"callWx9kLm2pQ7","type":"function","function":{"name":"get_weather","arguments":"{}"}}]}`, ""),
		r290taChatChunk(`{}`, "tool_calls"),
	}
	evs := r290taDecodeChatStream(t, chunks)
	agg := &bridge.Aggregate{}
	agg.AddAll(evs)
	resp := agg.Response()
	if resp == nil || len(resp.Content) != 2 {
		t.Fatalf("want 2 blocks (text, tool_use), got %+v", resp)
	}
	if resp.Content[0].Type != ir.BlockText || resp.Content[0].Text != "Only before" {
		t.Fatalf("block[0] = %+v", resp.Content[0])
	}
	if resp.Content[1].Type != ir.BlockToolUse || resp.Content[1].ToolUse == nil || resp.Content[1].ToolUse.ID != "callWx9kLm2pQ7" {
		t.Fatalf("block[1] = %+v", resp.Content[1])
	}
}
