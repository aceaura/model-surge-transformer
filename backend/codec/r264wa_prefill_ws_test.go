package codec_test

import (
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

type r264waWireBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type r264waWireMsg struct {
	Role    string            `json:"role"`
	Content []r264waWireBlock `json:"content"`
}

func r264waEncodeMessages(t *testing.T, model string, msgs []ir.Message) []r264waWireMsg {
	t.Helper()
	out, ok := codec.Outbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("anthropic outbound missing")
	}
	lr, ok := out.(codec.LossyEncoder)
	if !ok {
		t.Fatal("anthropic outbound not LossyEncoder")
	}
	req := &ir.Request{Model: model, MaxTokens: 1024, Messages: msgs}
	body, _, err := lr.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy: %v", err)
	}
	body2, err := out.EncodeRequest(req)
	if err != nil || string(body2) != string(body) {
		t.Fatalf("EncodeRequest mismatch with EncodeRequestLossy: err=%v", err)
	}
	var w struct {
		Messages []r264waWireMsg `json:"messages"`
	}
	if err := json.Unmarshal(body, &w); err != nil {
		t.Fatalf("unmarshal wire body: %v", err)
	}
	return w.Messages
}

func r264waUserText(s string) ir.Message {
	return ir.Message{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: s}}}
}

func r264waAsstText(s string) ir.Message {
	return ir.Message{Role: ir.RoleAssistant, Content: []ir.Block{{Type: ir.BlockText, Text: s}}}
}

func TestR264WAAnthropicPrefillTrimsTrailingWhitespace(t *testing.T) {
	cases := []struct{ prefill, want string }{
		{"Here is the requested summary:\n", "Here is the requested summary:"},
		{"Answer: ", "Answer:"},
		{"Partial JSON:\r\n\t", "Partial JSON:"},
		{"Here is the code:   ", "Here is the code:"},
	}
	for _, tc := range cases {
		msgs := r264waEncodeMessages(t, "claude-sonnet-4-5", []ir.Message{
			r264waUserText("Give me the answer"), r264waAsstText(tc.prefill),
		})
		if len(msgs) != 2 {
			t.Fatalf("prefill %q: got %d wire messages, want 2: %+v", tc.prefill, len(msgs), msgs)
		}
		last := msgs[len(msgs)-1]
		if last.Role != "assistant" {
			t.Errorf("prefill %q: last role = %s, want assistant", tc.prefill, last.Role)
			continue
		}
		if len(last.Content) == 0 || last.Content[len(last.Content)-1].Text != tc.want {
			t.Errorf("prefill %q: last text block = %+v, want text %q", tc.prefill, last.Content, tc.want)
		}
	}
}

func TestR264WAPrefillWhitespacePositiveControls(t *testing.T) {
	// Clean prefill without trailing whitespace stays verbatim.
	msgs := r264waEncodeMessages(t, "claude-sonnet-4-5", []ir.Message{
		r264waUserText("Summarize"), r264waAsstText("Here is the summary:"),
	})
	if len(msgs) != 2 || msgs[1].Role != "assistant" || msgs[1].Content[0].Text != "Here is the summary:" {
		t.Fatalf("clean prefill altered: %+v", msgs)
	}
	// Last user message keeps its trailing space (Anthropic only restricts assistant prefill).
	msgs = r264waEncodeMessages(t, "claude-sonnet-4-5", []ir.Message{
		r264waAsstText("previous answer"), r264waUserText("follow up question "),
	})
	if msgs[len(msgs)-1].Role != "user" || !strings.HasSuffix(msgs[len(msgs)-1].Content[0].Text, "question ") {
		t.Fatalf("user trailing space was trimmed: %+v", msgs[len(msgs)-1])
	}
	// Non-final assistant message text is not trimmed.
	msgs = r264waEncodeMessages(t, "claude-sonnet-4-5", []ir.Message{
		r264waUserText("first question"), r264waAsstText("earlier partial "), r264waUserText("continue"),
	})
	if len(msgs) != 3 || msgs[1].Role != "assistant" || msgs[1].Content[0].Text != "earlier partial " {
		t.Fatalf("non-final assistant text trimmed: %+v", msgs[0])
	}
	// Claude 4.6 prefill gate still removes pure-text prefill and ends on user.
	msgs = r264waEncodeMessages(t, "claude-sonnet-4-6", []ir.Message{
		r264waUserText("Summarize"), r264waAsstText("Here is the summary: "),
	})
	if msgs[len(msgs)-1].Role != "user" {
		t.Fatalf("claude-sonnet-4-6 prefill gate not applied: %+v", msgs)
	}
}
