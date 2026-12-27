// Placement: backend/codec/chatcompletions/r245t_late_sig_test.go (package chatcompletions_test)
package chatcompletions_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/bridge"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

const r245taSig = "EqQBCgIYAhIM1gbcDa9GJwZA2b"

func r245taFeedStream(t *testing.T, d codec.StreamDecoder, dataLines []string) []ir.Event {
	t.Helper()
	var evs []ir.Event
	for _, data := range dataLines {
		got, err := d.Feed("", data)
		if err != nil {
			t.Fatalf("Feed(%s): %v", data, err)
		}
		evs = append(evs, got...)
	}
	return append(evs, d.Finish()...)
}

func r245taIRFromChatStream(t *testing.T, dataLines []string) (*ir.Response, []string) {
	t.Helper()
	up, ok := codec.Outbound(codec.ProtocolChatCompletions)
	if !ok {
		t.Fatal("chat outbound missing")
	}
	d := up.NewStreamDecoder()
	var agg ir.Aggregator
	for _, e := range r245taFeedStream(t, d, dataLines) {
		agg.Add(e)
	}
	var notes []string
	if sn, ok := d.(interface{ Notes() []string }); ok {
		notes = sn.Notes()
	}
	return agg.Response(), notes
}

func r245taChatToAnthropicSSE(t *testing.T, dataLines []string) []map[string]any {
	t.Helper()
	up, _ := codec.Outbound(codec.ProtocolChatCompletions)
	down, _ := codec.Inbound(codec.ProtocolAnthropic)
	br := bridge.New(up.NewStreamDecoder(), down.NewStreamEncoder(&ir.Request{Model: "claude-sonnet-4-5"}))
	var raw [][]byte
	for _, data := range dataLines {
		frames, err := br.Feed("", data)
		if err != nil {
			t.Fatalf("bridge Feed: %v", err)
		}
		raw = append(raw, frames...)
	}
	raw = append(raw, br.Finish()...)
	var events []map[string]any
	for _, f := range raw {
		for _, line := range strings.Split(string(f), "\n") {
			if strings.HasPrefix(line, "data:") {
				payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
				if payload == "" || payload == "[DONE]" {
					continue
				}
				var m map[string]any
				if err := json.Unmarshal([]byte(payload), &m); err != nil {
					t.Fatalf("bad sse json %s: %v", payload, err)
				}
				events = append(events, m)
			}
		}
	}
	return events
}

func r245taAssertCleanAnthropicBlocks(t *testing.T, events []map[string]any, wantTypes []string) {
	t.Helper()
	openType := map[int]string{}
	var gotTypes []string
	badSig := 0
	for _, m := range events {
		switch m["type"] {
		case "content_block_start":
			idx := int(m["index"].(float64))
			cb := m["content_block"].(map[string]any)
			openType[idx] = cb["type"].(string)
			gotTypes = append(gotTypes, cb["type"].(string))
		case "content_block_delta":
			idx := int(m["index"].(float64))
			dl := m["delta"].(map[string]any)
			if dl["type"] == "signature_delta" {
				if openType[idx] != "thinking" {
					badSig++
				}
			}
		case "content_block_stop":
			idx := int(m["index"].(float64))
			delete(openType, idx)
		}
	}
	if badSig != 0 {
		t.Errorf("signature_delta targeted closed or non-thinking block %d time(s)", badSig)
	}
	if strings.Join(gotTypes, ",") != strings.Join(wantTypes, ",") {
		t.Errorf("content_block_start types = %v, want %v", gotTypes, wantTypes)
	}
}

func TestR245TALateReasoningSignatureNoPhantomBlockAfterText(t *testing.T) {
	lines := []string{
		`{"id":"chatcmpl-r245ta1","object":"chat.completion.chunk","created":1700000001,"model":"gpt-5.2","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"Weigh both options carefully."},"finish_reason":null}]}`,
		`{"id":"chatcmpl-r245ta1","object":"chat.completion.chunk","created":1700000001,"model":"gpt-5.2","choices":[{"index":0,"delta":{"content":"Option A is safer."},"finish_reason":null}]}`,
		`{"id":"chatcmpl-r245ta1","object":"chat.completion.chunk","created":1700000001,"model":"gpt-5.2","choices":[{"index":0,"delta":{"reasoning_details":[{"type":"reasoning.text","signature":"` + r245taSig + `"}]},"finish_reason":null}]}`,
		`{"id":"chatcmpl-r245ta1","object":"chat.completion.chunk","created":1700000001,"model":"gpt-5.2","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":9,"total_tokens":21}}`,
		`[DONE]`,
	}
	resp, _ := r245taIRFromChatStream(t, lines)
	if len(resp.Content) != 2 || resp.Content[0].Type != ir.BlockThinking || resp.Content[1].Type != ir.BlockText {
		t.Errorf("IR content blocks = %+v, want [thinking text] with no detached signature block", resp.Content)
	}
	evs := r245taChatToAnthropicSSE(t, lines)
	r245taAssertCleanAnthropicBlocks(t, evs, []string{"thinking", "text"})
}

func TestR245TAPositiveOnTimeSignatureAttachesInsideThinking(t *testing.T) {
	lines := []string{
		`{"id":"chatcmpl-r245tac1","object":"chat.completion.chunk","created":1700000003,"model":"gpt-5.2","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"Plan the answer."},"finish_reason":null}]}`,
		`{"id":"chatcmpl-r245tac1","object":"chat.completion.chunk","created":1700000003,"model":"gpt-5.2","choices":[{"index":0,"delta":{"reasoning_details":[{"type":"reasoning.text","signature":"` + r245taSig + `"}]},"finish_reason":null}]}`,
		`{"id":"chatcmpl-r245tac1","object":"chat.completion.chunk","created":1700000003,"model":"gpt-5.2","choices":[{"index":0,"delta":{"content":"Done."},"finish_reason":null}]}`,
		`{"id":"chatcmpl-r245tac1","object":"chat.completion.chunk","created":1700000003,"model":"gpt-5.2","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`,
		`[DONE]`,
	}
	resp, notes := r245taIRFromChatStream(t, lines)
	if len(resp.Content) != 2 || resp.Content[0].Type != ir.BlockThinking || resp.Content[1].Type != ir.BlockText {
		t.Fatalf("control IR blocks = %+v, want [thinking text]", resp.Content)
	}
	if resp.Content[0].Thinking == nil || resp.Content[0].Thinking.Signature != r245taSig {
		t.Errorf("thinking signature = %+v, want %s", resp.Content[0].Thinking, r245taSig)
	}
	if strings.Contains(strings.Join(notes, ";"), "dropped late reasoning signature") {
		t.Errorf("unexpected late-signature drop note on on-time control: %v", notes)
	}
	evs := r245taChatToAnthropicSSE(t, lines)
	r245taAssertCleanAnthropicBlocks(t, evs, []string{"thinking", "text"})
	sawSigOnZero := false
	for _, m := range evs {
		if m["type"] == "content_block_delta" {
			dl := m["delta"].(map[string]any)
			if dl["type"] == "signature_delta" && int(m["index"].(float64)) == 0 && dl["signature"] == r245taSig {
				sawSigOnZero = true
			}
		}
	}
	if !sawSigOnZero {
		t.Errorf("expected signature_delta on thinking index 0 in on-time control")
	}
}

func TestR245TAPositivePlainReasoningAndTextUnchanged(t *testing.T) {
	lines := []string{
		`{"id":"chatcmpl-r245tac2","object":"chat.completion.chunk","created":1700000004,"model":"gpt-5.2","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"Think."},"finish_reason":null}]}`,
		`{"id":"chatcmpl-r245tac2","object":"chat.completion.chunk","created":1700000004,"model":"gpt-5.2","choices":[{"index":0,"delta":{"content":"Answer"},"finish_reason":null}]}`,
		`{"id":"chatcmpl-r245tac2","object":"chat.completion.chunk","created":1700000004,"model":"gpt-5.2","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":4,"completion_tokens":3,"total_tokens":7}}`,
		`[DONE]`,
	}
	resp, _ := r245taIRFromChatStream(t, lines)
	if len(resp.Content) != 2 || resp.Content[0].Type != ir.BlockThinking || resp.Content[1].Type != ir.BlockText {
		t.Fatalf("plain stream blocks = %+v", resp.Content)
	}
	evs := r245taChatToAnthropicSSE(t, lines)
	r245taAssertCleanAnthropicBlocks(t, evs, []string{"thinking", "text"})
}
