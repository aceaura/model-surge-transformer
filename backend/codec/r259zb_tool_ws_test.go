package codec_test

import (
	"bytes"
	"encoding/json"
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

func r259zbAnthropicToolSSE(partials ...string) string {
	frames := []string{
		`event: message_start` + "\n" + `data: {"type":"message_start","message":{"id":"msg_01WxYzAbCdEfGh","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[],"usage":{"input_tokens":12,"output_tokens":1}}}`,
		`event: content_block_start` + "\n" + `data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_01WxYzAbCd","name":"search_docs","input":{}}}`,
	}
	for _, p := range partials {
		b, _ := json.Marshal(p)
		frames = append(frames, `event: content_block_delta`+"\n"+`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":`+string(b)+`}}`)
	}
	frames = append(frames,
		`event: content_block_stop`+"\n"+`data: {"type":"content_block_stop","index":0}`,
		`event: message_delta`+"\n"+`data: {"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":18}}`,
		`event: message_stop`+"\n"+`data: {"type":"message_stop"}`,
	)
	return strings.Join(frames, "\n\n") + "\n\n"
}

func r259zbBridge(t *testing.T, client string, raw string) string {
	t.Helper()
	upOC, ok := codec.Outbound("anthropic")
	if !ok {
		t.Fatal("anthropic outbound missing")
	}
	clIC, ok := codec.Inbound(client)
	if !ok {
		t.Fatalf("%s inbound missing", client)
	}
	s := bridge.New(upOC.NewStreamDecoder(), clIC.NewStreamEncoder(&ir.Request{Model: "m", Stream: true}))
	s.SetProtocols("anthropic", client)
	var buf bytes.Buffer
	sc := codec.NewFrameScanner(strings.NewReader(raw))
	for sc.Scan() {
		f := sc.Frame()
		bs, err := s.Feed(f.Event, f.Data)
		if err != nil {
			t.Fatalf("bridge feed: %v", err)
		}
		for _, b := range bs {
			buf.Write(b)
		}
	}
	for _, b := range s.Finish() {
		buf.Write(b)
	}
	return buf.String()
}

func r259zbChatToolArgs(t *testing.T, sse string) string {
	t.Helper()
	var args strings.Builder
	for _, line := range strings.Split(sse, "\n") {
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		raw := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if raw == "" || raw == "[DONE]" {
			continue
		}
		var m struct {
			Choices []struct {
				Delta struct {
					ToolCalls []struct {
						Function struct {
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatalf("chat chunk json: %v", err)
		}
		for _, c := range m.Choices {
			for _, tc := range c.Delta.ToolCalls {
				args.WriteString(tc.Function.Arguments)
			}
		}
	}
	return args.String()
}

func r259zbResponsesArgs(t *testing.T, sse string) (concat, done, itemDone string) {
	t.Helper()
	var cb strings.Builder
	for _, line := range strings.Split(sse, "\n") {
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		raw := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if raw == "" || raw == "[DONE]" {
			continue
		}
		var m struct {
			Type      string `json:"type"`
			Delta     string `json:"delta"`
			Arguments string `json:"arguments"`
			Item      struct {
				Type      string `json:"type"`
				Arguments string `json:"arguments"`
			} `json:"item"`
		}
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatalf("responses event json: %v", err)
		}
		switch m.Type {
		case "response.function_call_arguments.delta":
			cb.WriteString(m.Delta)
		case "response.function_call_arguments.done":
			done = m.Arguments
		case "response.output_item.done":
			if m.Item.Type == "function_call" {
				itemDone = m.Item.Arguments
			}
		}
	}
	return cb.String(), done, itemDone
}

func TestR259ZBInteriorSpaceToolArgsToChat(t *testing.T) {
	sse := r259zbAnthropicToolSSE(`{"query":"alpha`, ` `, `beta`, `  `, `gamma"}`)
	got := r259zbChatToolArgs(t, r259zbBridge(t, "chat_completions", sse))
	want := `{"query":"alpha beta  gamma"}`
	if got != want {
		t.Fatalf("chat concatenated arguments = %q, want %q", got, want)
	}
	var parsed map[string]string
	if err := json.Unmarshal([]byte(got), &parsed); err != nil || parsed["query"] != "alpha beta  gamma" {
		t.Fatalf("chat arguments invalid JSON or wrong value: %v %#v", err, parsed)
	}
}

func TestR259ZBInteriorSpaceToolArgsToResponses(t *testing.T) {
	sse := r259zbAnthropicToolSSE(`{"query":"alpha`, ` `, `beta`, `  `, `gamma"}`)
	concat, done, itemDone := r259zbResponsesArgs(t, r259zbBridge(t, "responses", sse))
	want := `{"query":"alpha beta  gamma"}`
	if concat != want || done != want || itemDone != want {
		t.Fatalf("responses arguments concat=%q done=%q itemDone=%q, want all %q", concat, done, itemDone, want)
	}
}

func TestR259ZBWhitespaceOnlyArgsStillEmptyObjectPositive(t *testing.T) {
	sse := r259zbAnthropicToolSSE(`  `, `   `)
	chatArgs := r259zbChatToolArgs(t, r259zbBridge(t, "chat_completions", sse))
	if chatArgs != "{}" {
		t.Fatalf("whitespace-only chat args = %q, want {}", chatArgs)
	}
	concat, done, itemDone := r259zbResponsesArgs(t, r259zbBridge(t, "responses", sse))
	if concat != "{}" || done != "{}" || itemDone != "{}" {
		t.Fatalf("whitespace-only responses args concat=%q done=%q itemDone=%q, want all {}", concat, done, itemDone)
	}
}

func TestR259ZBLeadingBlankAndNormalArgsUnchangedPositive(t *testing.T) {
	sse := r259zbAnthropicToolSSE(`  `, `{"limit":`, `2}`)
	chatArgs := r259zbChatToolArgs(t, r259zbBridge(t, "chat_completions", sse))
	if chatArgs != `{"limit":2}` {
		t.Fatalf("chat args = %q, want {\"limit\":2}", chatArgs)
	}
	concat, done, itemDone := r259zbResponsesArgs(t, r259zbBridge(t, "responses", sse))
	if concat != `{"limit":2}` || done != `{"limit":2}` || itemDone != `{"limit":2}` {
		t.Fatalf("responses args concat=%q done=%q itemDone=%q, want all {\"limit\":2}", concat, done, itemDone)
	}
}
