package codec_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

type w13AnthropicWire struct {
	Thinking *struct {
		Type string `json:"type"`
	} `json:"thinking"`
	Messages []struct {
		Role    string `json:"role"`
		Content []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Thinking string `json:"thinking"`
			Name     string `json:"name"`
		} `json:"content"`
	} `json:"messages"`
}

func w13Inbound(t *testing.T, name string) codec.InboundCodec {
	t.Helper()
	ic, ok := codec.Inbound(name)
	if !ok {
		t.Fatalf("inbound %q not registered", name)
	}
	return ic
}

func w13Outbound(t *testing.T, name string) codec.OutboundCodec {
	t.Helper()
	oc, ok := codec.Outbound(name)
	if !ok {
		t.Fatalf("outbound %q not registered", name)
	}
	return oc
}

func w13CountIRThinkingBlocks(req *ir.Request) int {
	n := 0
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.Type == ir.BlockThinking {
				n++
			}
		}
	}
	return n
}

func w13AssertDisabledWireClean(t *testing.T, b []byte) w13AnthropicWire {
	t.Helper()
	var w w13AnthropicWire
	if err := json.Unmarshal(b, &w); err != nil {
		t.Fatalf("wire is not valid JSON: %v\n%s", err, b)
	}
	if w.Thinking == nil || w.Thinking.Type != "disabled" {
		t.Fatalf("thinking.type on wire = %+v, want disabled", w.Thinking)
	}
	badBlocks := 0
	for _, m := range w.Messages {
		if m.Role != "assistant" {
			continue
		}
		if len(m.Content) == 0 {
			t.Fatalf("assistant message has empty content after shaping: %s", b)
		}
		for _, blk := range m.Content {
			if blk.Type == "thinking" || blk.Type == "redacted_thinking" {
				badBlocks++
			}
		}
	}
	if badBlocks != 0 {
		t.Fatalf("wire emits %d thinking/redacted_thinking blocks in assistant history while sending thinking.type=disabled (Anthropic rejects this with HTTP 400): %s", badBlocks, b)
	}
	return w
}

func TestW13AnthropicDisabledThinkingStripsHistoryBlocks(t *testing.T) {
	body := []byte(`{
  "model": "claude-sonnet-4-5",
  "max_tokens": 1024,
  "thinking": {"type": "disabled"},
  "messages": [
    {"role": "user", "content": "hi"},
    {"role": "assistant", "content": [
      {"type": "thinking", "thinking": "secret plan", "signature": "sig_abc"},
      {"type": "text", "text": "answer one"},
      {"type": "tool_use", "id": "toolu_1", "name": "lookup", "input": {"q": "x"}}
    ]},
    {"role": "user", "content": [{"type": "tool_result", "tool_use_id": "toolu_1", "content": "result"}]},
    {"role": "assistant", "content": [{"type": "redacted_thinking", "data": "encrypted_blob"}]},
    {"role": "user", "content": "next"},
    {"role": "assistant", "content": [{"type": "thinking", "thinking": "trailing only thought", "signature": "sig_2"}]}
  ]
}`)
	ic := w13Inbound(t, "anthropic")
	req, err := ic.DecodeRequest(body)
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	irThinkingBefore := w13CountIRThinkingBlocks(req)
	if irThinkingBefore != 3 {
		t.Fatalf("expected 3 IR thinking blocks after decode, got %d", irThinkingBefore)
	}
	oc := w13Outbound(t, "anthropic")
	lossy, ok := oc.(codec.LossyEncoder)
	if !ok {
		t.Fatal("anthropic outbound does not implement LossyEncoder")
	}
	b, notes, err := lossy.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy: %v", err)
	}
	w := w13AssertDisabledWireClean(t, b)

	// Non-thinking blocks must keep their relative order and content.
	var firstAssistantTexts []string
	var foundToolUse bool
	for _, m := range w.Messages {
		if m.Role != "assistant" {
			continue
		}
		for _, blk := range m.Content {
			if blk.Type == "text" && blk.Text == "answer one" {
				firstAssistantTexts = append(firstAssistantTexts, blk.Text)
			}
			if blk.Type == "tool_use" && blk.Name == "lookup" {
				foundToolUse = true
			}
		}
		break
	}
	if len(firstAssistantTexts) != 1 || !foundToolUse {
		t.Fatalf("non-thinking text/tool_use blocks from assistant history were lost: %s", b)
	}

	// Redacted-only and trailing-thinking-only assistant turns must keep non-empty
	// text content (no empty content arrays and no bogus extra user continuation).
	last := w.Messages[len(w.Messages)-1]
	if last.Role != "assistant" {
		t.Fatalf("last message role = %q, want assistant (trailing thinking strip should avoid continuation synthesis): %s", last.Role, b)
	}
	placeholderFound := false
	for _, m := range w.Messages {
		if m.Role != "assistant" {
			continue
		}
		if len(m.Content) == 1 && m.Content[0].Type == "text" && m.Content[0].Text != "" && m.Content[0].Text != "answer one" {
			placeholderFound = true
		}
	}
	if !placeholderFound {
		t.Fatalf("expected stripped-only-thinking assistant message to carry placeholder text block: %s", b)
	}

	// A loss note must report dropping historical thinking blocks.
	joined := strings.Join(notes, "\n")
	if !strings.Contains(joined, "thinking") || !strings.Contains(joined, "disabled") {
		t.Fatalf("expected loss note explaining removed thinking blocks for disabled thinking, got notes=%v", notes)
	}

	// EncodeRequest and EncodeRequestLossy must emit identical wire bytes.
	b2, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("EncodeRequest: %v", err)
	}
	if !bytes.Equal(b, b2) {
		t.Fatalf("EncodeRequest and EncodeRequestLossy differ:\n%s\n%s", b, b2)
	}

	// EncodeRequestLossy must not mutate caller's IR in place.
	if got := w13CountIRThinkingBlocks(req); got != irThinkingBefore {
		t.Fatalf("caller IR mutated by EncodeRequestLossy: thinking blocks %d -> %d", irThinkingBefore, got)
	}
}

func TestW13AnthropicDisabledThinkingCrossFamily(t *testing.T) {
	cases := []struct {
		name string
		in   string
		body string
	}{
		{
			name: "chat reasoning_effort none with reasoning_content",
			in:   "chat_completions",
			body: `{"model":"claude-sonnet-4-5","reasoning_effort":"none","messages":[{"role":"user","content":"hi"},{"role":"assistant","reasoning_content":"plan","content":"hello"},{"role":"user","content":"again"}]}`,
		},
		{
			name: "responses reasoning effort none with reasoning item",
			in:   "responses",
			body: `{"model":"claude-sonnet-4-5","reasoning":{"effort":"none"},"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]},{"type":"reasoning","summary":[{"type":"summary_text","text":"plan"}]},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hello"}]},{"type":"message","role":"user","content":[{"type":"input_text","text":"again"}]}]}`,
		},
		{
			name: "gemini thinkingBudget 0 with thought part",
			in:   "gemini",
			body: `{"model":"claude-sonnet-4-5","generationConfig":{"thinkingConfig":{"thinkingBudget":0}},"contents":[{"role":"user","parts":[{"text":"hi"}]},{"role":"model","parts":[{"text":"plan","thought":true},{"text":"hello"}]},{"role":"user","parts":[{"text":"again"}]}]}`,
		},
	}
	oc := w13Outbound(t, "anthropic")
	lossy := oc.(codec.LossyEncoder)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := w13Inbound(t, tc.in).DecodeRequest([]byte(tc.body))
			if err != nil {
				t.Fatalf("DecodeRequest: %v", err)
			}
			if req.Thinking == nil || !req.Thinking.Off() {
				t.Fatalf("expected IR Thinking.Off(), got %+v", req.Thinking)
			}
			b, _, err := lossy.EncodeRequestLossy(req)
			if err != nil {
				t.Fatalf("EncodeRequestLossy: %v", err)
			}
			w := w13AssertDisabledWireClean(t, b)
			foundHello := false
			for _, m := range w.Messages {
				for _, blk := range m.Content {
					if blk.Type == "text" && blk.Text == "hello" {
						foundHello = true
					}
				}
			}
			if !foundHello {
				t.Fatalf("assistant text 'hello' missing after stripping thinking blocks: %s", b)
			}
		})
	}
}

// Positive controls: enabled thinking keeps replayed thinking blocks, and
// always-on models (fable) where model caps already removed disabled keep theirs.
func TestW13AnthropicThinkingPositiveControlsUnchanged(t *testing.T) {
	cases := []struct {
		name        string
		model       string
		thinkingRaw string
		wantType    string // "" means thinking may be omitted or non-disabled
	}{
		{"enabled budget keeps thinking", "claude-sonnet-4-5", `"thinking":{"type":"enabled","budget_tokens":2048},`, "enabled"},
		{"fable rejects disabled so keeps thinking", "claude-fable-5", `"thinking":{"type":"disabled"},`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := `{"model":"` + tc.model + `","max_tokens":4096,` + tc.thinkingRaw + `"messages":[{"role":"user","content":"hi"},{"role":"assistant","content":[{"type":"thinking","thinking":"secret plan","signature":"sig_abc"},{"type":"text","text":"hello"}]},{"role":"user","content":"again"}]}`
			req, err := w13Inbound(t, "anthropic").DecodeRequest([]byte(raw))
			if err != nil {
				t.Fatalf("DecodeRequest: %v", err)
			}
			b, _, err := w13Outbound(t, "anthropic").(codec.LossyEncoder).EncodeRequestLossy(req)
			if err != nil {
				t.Fatalf("EncodeRequestLossy: %v", err)
			}
			var m map[string]any
			if err := json.Unmarshal(b, &m); err != nil {
				t.Fatal(err)
			}
			tObj, _ := m["thinking"].(map[string]any)
			if tc.wantType == "enabled" {
				if tObj == nil || tObj["type"] != "enabled" {
					t.Fatalf("expected thinking.type enabled, got %v", m["thinking"])
				}
			} else if tObj != nil && tObj["type"] == "disabled" {
				t.Fatalf("expected model caps to remove disabled on fable, got %v", m["thinking"])
			}
			if !strings.Contains(string(b), `"thinking":"secret plan"`) {
				t.Fatalf("expected historical thinking block to be kept, got %s", b)
			}
		})
	}
}
