package chatcompletions

import (
	"encoding/json"
	"testing"
)

func TestChatUsageDerivesCompletionFromTotalWhenOmittedNonStream(t *testing.T) {
	body := `{"id":"c1","object":"chat.completion","created":1,"model":"gpt","choices":[{"index":0,"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"total_tokens":145}}`
	resp, err := DecodeResponse([]byte(body))
	if err != nil {
		t.Fatalf("DecodeResponse: %v", err)
	}
	if resp.Usage.InputTokens != 100 || resp.Usage.OutputTokens != 45 {
		t.Errorf("usage = %+v, want input=100 output=45", resp.Usage)
	}
	out, err := EncodeResponse(resp)
	if err != nil {
		t.Fatalf("EncodeResponse: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	u := m["usage"].(map[string]any)
	if u["completion_tokens"] != float64(45) || u["total_tokens"] != float64(145) {
		t.Errorf("re-encoded chat usage = %v, want completion=45 total=145", u)
	}
}

func TestChatUsageTotalMinusGrossPromptWithCache(t *testing.T) {
	body := `{"id":"c1","object":"chat.completion","created":1,"model":"gpt","choices":[{"index":0,"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"total_tokens":145,"prompt_tokens_details":{"cached_tokens":30}}}`
	resp, err := DecodeResponse([]byte(body))
	if err != nil {
		t.Fatalf("DecodeResponse: %v", err)
	}
	if resp.Usage.OutputTokens != 45 || resp.Usage.CacheReadTokens != 30 || resp.Usage.InputTokens != 70 {
		t.Errorf("usage = %+v, want output=45 cache=30 freshInput=70", resp.Usage)
	}
}

func TestChatStreamUsageTotalTokensMergedFallback(t *testing.T) {
	d := newStreamDecoder()
	frames := []string{
		`{"id":"c1","choices":[{"index":0,"delta":{"role":"assistant","content":"hi"}}],"usage":{"prompt_tokens":100}}`,
		`{"id":"c1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"total_tokens":145}}`,
	}
	for _, fr := range frames {
		if _, err := d.Feed("", fr); err != nil {
			t.Fatalf("Feed: %v", err)
		}
	}
	if d.usage == nil || d.usage.OutputTokens != 45 || d.usage.InputTokens != 100 {
		t.Errorf("stream merged usage = %+v, want input=100 output=45", d.usage)
	}
}

func TestChatStreamExplicitCompletionZeroWithoutTotalStaysZero(t *testing.T) {
	u := feedChatUsageChunks(t, []string{
		`{"id":"c1","choices":[{"index":0,"delta":{"content":"hi"},"finish_reason":null}],"usage":{"prompt_tokens":100,"completion_tokens":10,"total_tokens":110}}`,
		`{"id":"c1","choices":[],"usage":{"completion_tokens":0}}`,
	})
	if u.OutputTokens != 0 {
		t.Errorf("explicit completion_tokens:0 without total_tokens resurrected stale total: %+v", u)
	}
}
