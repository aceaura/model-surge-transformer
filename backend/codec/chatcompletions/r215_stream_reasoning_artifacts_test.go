package chatcompletions_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/bridge"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r215RunChatToAnthropicStream(t *testing.T, upstreamFrames []string) (string, *ir.Response) {
	t.Helper()
	up, ok := codec.Outbound(codec.ProtocolChatCompletions)
	if !ok {
		t.Fatal("chatcompletions outbound codec missing")
	}
	down, ok := codec.Inbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("anthropic inbound codec missing")
	}
	br := bridge.New(up.NewStreamDecoder(), down.NewStreamEncoder(&ir.Request{Model: "claude-test"}))
	var sb strings.Builder
	feed := func(raw string) {
		frames, err := br.Feed("", raw)
		if err != nil {
			t.Fatalf("bridge Feed err on %s: %v", raw, err)
		}
		for _, f := range frames {
			sb.Write(f)
			if len(f) == 0 || f[len(f)-1] != '\n' {
				sb.WriteByte('\n')
			}
		}
	}
	for _, raw := range upstreamFrames {
		feed(raw)
	}
	for _, f := range br.Finish() {
		sb.Write(f)
		if len(f) == 0 || f[len(f)-1] != '\n' {
			sb.WriteByte('\n')
		}
	}
	sse := sb.String()

	// Aggregate IR directly from the upstream decoder as well for structural checks.
	sd := up.NewStreamDecoder()
	var agg ir.Aggregator
	for _, raw := range upstreamFrames {
		evs, err := sd.Feed("", raw)
		if err != nil {
			t.Fatalf("dec.Feed err: %v", err)
		}
		for _, ev := range evs {
			agg.Add(ev)
		}
	}
	for _, ev := range sd.Finish() {
		agg.Add(ev)
	}
	return sse, agg.Response()
}

func TestR215StreamReasoningEncryptedAndSignatureToAnthropic(t *testing.T) {
	upstream := []string{
		`{"id":"chatcmpl-s1","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"delta":{"role":"assistant"}}]}`,
		`{"id":"chatcmpl-s1","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"delta":{"reasoning_details":[{"type":"reasoning.encrypted","data":"REDACTED_BLOB_STREAM_1"}]}}]}`,
		`{"id":"chatcmpl-s1","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"delta":{"reasoning_details":[{"type":"reasoning.text","text":"checking weather","index":0}]}}]}`,
		`{"id":"chatcmpl-s1","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"delta":{"reasoning_details":[{"type":"reasoning.text","signature":"EqQBCgIYAhIM1gbcDa9GJwZA2b","index":0}]}}]}`,
		`{"id":"chatcmpl-s1","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"SF\"}"}}]}}]}`,
		`{"id":"chatcmpl-s1","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		`[DONE]`,
	}
	sse, resp := r215RunChatToAnthropicStream(t, upstream)

	// IR-level structural checks.
	var redCount int
	var redData []string
	var thinkTexts strings.Builder
	for _, b := range resp.Content {
		if b.Type != ir.BlockThinking || b.Thinking == nil {
			continue
		}
		if b.Thinking.Redacted {
			redCount++
			redData = append(redData, b.Thinking.RedactedData)
		} else {
			thinkTexts.WriteString(b.Thinking.Text)
		}
	}
	if redCount != 1 || len(redData) != 1 || redData[0] != "REDACTED_BLOB_STREAM_1" {
		t.Errorf("IR redacted blocks = %v (count=%d), want single [REDACTED_BLOB_STREAM_1]", redData, redCount)
	}
	if thinkTexts.String() != "checking weather" {
		t.Errorf("IR thinking text = %q, want %q", thinkTexts.String(), "checking weather")
	}

	// Outbound Anthropic SSE checks.
	if !strings.Contains(sse, `"type":"redacted_thinking"`) || !strings.Contains(sse, `REDACTED_BLOB_STREAM_1`) {
		t.Errorf("outbound Anthropic SSE missing redacted_thinking block")
	}
	if !strings.Contains(sse, `"type":"signature_delta"`) || !strings.Contains(sse, `"signature":"EqQBCgIYAhIM1gbcDa9GJwZA2b"`) {
		t.Errorf("outbound Anthropic SSE missing signature_delta")
	}
	// Signature must arrive before the thinking block's content_block_stop.
	sigPos := strings.Index(sse, `"type":"signature_delta"`)
	thinkDeltaPos := strings.Index(sse, `"type":"thinking_delta"`)
	if sigPos < 0 || thinkDeltaPos < 0 || sigPos < thinkDeltaPos {
		t.Errorf("signature_delta must follow thinking_delta (think=%d, sig=%d)", thinkDeltaPos, sigPos)
	}
	if strings.Count(sse, `"type":"tool_use"`) != 1 || !strings.Contains(sse, `"stop_reason":"tool_use"`) {
		t.Errorf("expected single tool_use and stop_reason tool_use; got tool_use count=%d", strings.Count(sse, `"type":"tool_use"`))
	}
	t.Logf("outbound SSE:\n%s", sse)
}

func TestR215StreamReasoningGAAAAExcludedPositiveControl(t *testing.T) {
	upstream := []string{
		`{"id":"chatcmpl-ctrl","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"delta":{"role":"assistant"}}]}`,
		`{"id":"chatcmpl-ctrl","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"delta":{"reasoning_details":[{"type":"reasoning.encrypted","data":"gAAAA_openai_ciphertext"}]}}]}`,
		`{"id":"chatcmpl-ctrl","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"delta":{"reasoning_content":"plain thought"}}]}`,
		`{"id":"chatcmpl-ctrl","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"delta":{"content":"hello"}}]}`,
		`{"id":"chatcmpl-ctrl","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		`[DONE]`,
	}
	sse, resp := r215RunChatToAnthropicStream(t, upstream)
	if strings.Contains(sse, "redacted_thinking") || strings.Contains(sse, "gAAAA_openai_ciphertext") {
		t.Fatalf("gAAAA ciphertext must not become redacted_thinking:\n%s", sse)
	}
	var thought string
	for _, b := range resp.Content {
		if b.Type == ir.BlockThinking && b.Thinking != nil {
			thought += b.Thinking.Text
		}
	}
	if thought != "plain thought" {
		t.Fatalf("thinking text = %q, want plain thought", thought)
	}
	if !strings.Contains(sse, `"type":"thinking_delta"`) || !strings.Contains(sse, `"stop_reason":"end_turn"`) {
		t.Fatalf("positive control outbound SSE unexpected:\n%s", sse)
	}
}
