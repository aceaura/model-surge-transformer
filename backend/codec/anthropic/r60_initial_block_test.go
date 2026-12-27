package anthropic_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r60EncodeStream(t *testing.T, target string, req *ir.Request, evs []ir.Event) string {
	t.Helper()
	ic, ok := codec.Inbound(target)
	if !ok {
		t.Fatalf("inbound %s missing", target)
	}
	enc := ic.NewStreamEncoder(req)
	var sb strings.Builder
	for _, ev := range evs {
		frames, err := enc.Encode(ev)
		if err != nil {
			t.Fatalf("%s Encode: %v", target, err)
		}
		for _, f := range frames {
			sb.Write(f)
			sb.WriteByte('\n')
		}
	}
	for _, f := range enc.Finish() {
		sb.Write(f)
		sb.WriteByte('\n')
	}
	return sb.String()
}

func r60SSEFrames(t *testing.T, sse string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(sse, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(payload), &m); err != nil {
			t.Fatalf("bad SSE json %q: %v", payload, err)
		}
		out = append(out, m)
	}
	return out
}

func TestR60AnthropicInitialBlockTextDeliveredAcrossProtocols(t *testing.T) {
	frames := [][2]string{
		{"message_start", `{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","content":[],"model":"claude-sonnet-4-6","stop_reason":null,"usage":{"input_tokens":10,"output_tokens":1}}}`},
		{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"Hello, "}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"world"}}`},
		{"content_block_stop", `{"type":"content_block_stop","index":0}`},
		{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":5}}`},
		{"message_stop", `{"type":"message_stop"}`},
	}
	evs, _ := feedAnthStream(t, frames)

	// 1. IR 层：骨架 text 必须清空，初始内容走紧随的 EvTextDelta，聚合不重复。
	var skeletonText string
	var deltas []string
	for _, ev := range evs {
		if ev.Type == ir.EvBlockStart && ev.Block != nil {
			skeletonText += ev.Block.Text
		}
		if ev.Type == ir.EvTextDelta {
			deltas = append(deltas, ev.Text)
		}
	}
	if skeletonText != "" {
		t.Fatalf("EvBlockStart skeleton must have empty text, got %q", skeletonText)
	}
	if strings.Join(deltas, "") != "Hello, world" || len(deltas) != 2 {
		t.Fatalf("expected two text deltas [Hello,  world], got %v", deltas)
	}

	req := &ir.Request{Model: "m", Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}}}

	// 2. Chat 跨族：content 增量拼接应为 Hello, world。
	chatSSE := r60EncodeStream(t, codec.ProtocolChatCompletions, req, evs)
	var chatText string
	for _, m := range r60SSEFrames(t, chatSSE) {
		if ch, ok := m["choices"].([]any); ok && len(ch) > 0 {
			choice := ch[0].(map[string]any)
			if delta, ok := choice["delta"].(map[string]any); ok {
				if s, ok := delta["content"].(string); ok {
					chatText += s
				}
			}
		}
	}
	if chatText != "Hello, world" {
		t.Fatalf("chat cross-protocol lost initial text: got %q in %s", chatText, chatSSE)
	}

	// 3. Gemini 跨族：parts.text 拼接应为 Hello, world。
	gemSSE := r60EncodeStream(t, codec.ProtocolGemini, req, evs)
	var gemText string
	for _, m := range r60SSEFrames(t, gemSSE) {
		if cands, ok := m["candidates"].([]any); ok && len(cands) > 0 {
			cand := cands[0].(map[string]any)
			if content, ok := cand["content"].(map[string]any); ok {
				if parts, ok := content["parts"].([]any); ok {
					for _, p := range parts {
						if pm, ok := p.(map[string]any); ok {
							if s, ok := pm["text"].(string); ok {
								if th, ok := pm["thought"].(bool); ok && th {
									continue
								}
								gemText += s
							}
						}
					}
				}
			}
		}
	}
	if gemText != "Hello, world" {
		t.Fatalf("gemini cross-protocol lost initial text: got %q in %s", gemText, gemSSE)
	}

	// 4. Anthropic 同族：开块 text 为空串，后续 text_delta 给出完整内容（无双份）。
	antSSE := r60EncodeStream(t, codec.ProtocolAnthropic, req, evs)
	startTexts := []string{}
	deltaTexts := []string{}
	for _, m := range r60SSEFrames(t, antSSE) {
		switch m["type"] {
		case "content_block_start":
			cb := m["content_block"].(map[string]any)
			if cb["type"] == "text" {
				startTexts = append(startTexts, cb["text"].(string))
			}
		case "content_block_delta":
			d := m["delta"].(map[string]any)
			if d["type"] == "text_delta" {
				deltaTexts = append(deltaTexts, d["text"].(string))
			}
		}
	}
	if len(startTexts) != 1 || startTexts[0] != "" || strings.Join(deltaTexts, "") != "Hello, world" {
		t.Fatalf("anthropic re-encode mismatch: starts=%v deltas=%v", startTexts, deltaTexts)
	}
}

func TestR60AnthropicInitialThinkingDeliveredAsDelta(t *testing.T) {
	frames := [][2]string{
		{"message_start", `{"type":"message_start","message":{"id":"msg_2","type":"message","role":"assistant","content":[],"model":"claude-sonnet-4-6","stop_reason":null,"usage":{"input_tokens":10,"output_tokens":1}}}`},
		{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"let me ","signature":""}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"check"}}`},
		{"content_block_stop", `{"type":"content_block_stop","index":0}`},
		{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":5}}`},
		{"message_stop", `{"type":"message_stop"}`},
	}
	evs, _ := feedAnthStream(t, frames)
	var skelThink string
	var thinkDeltas []string
	for _, ev := range evs {
		if ev.Type == ir.EvBlockStart && ev.Block != nil && ev.Block.Thinking != nil {
			skelThink += ev.Block.Thinking.Text
		}
		if ev.Type == ir.EvThinkingDelta {
			thinkDeltas = append(thinkDeltas, ev.Text)
		}
	}
	if skelThink != "" || strings.Join(thinkDeltas, "") != "let me check" {
		t.Fatalf("initial thinking not normalized to delta: skel=%q deltas=%v", skelThink, thinkDeltas)
	}

	req := &ir.Request{Model: "m"}
	chatSSE := r60EncodeStream(t, codec.ProtocolChatCompletions, req, evs)
	if !strings.Contains(chatSSE, "let me ") || !strings.Contains(chatSSE, "check") {
		t.Fatalf("chat reasoning_content lost initial thinking: %s", chatSSE)
	}

	// 空初始 text 不产生额外空增量。
	emptyFrames := [][2]string{
		{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
	}
	evsEmpty, _ := feedAnthStream(t, emptyFrames)
	for _, ev := range evsEmpty {
		if ev.Type == ir.EvTextDelta {
			t.Fatalf("unexpected text delta for empty initial text: %+v", ev)
		}
	}
}
