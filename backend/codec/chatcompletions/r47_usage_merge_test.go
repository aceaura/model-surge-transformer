package chatcompletions

import (
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func feedChatUsageChunks(t *testing.T, chunks []string) ir.Usage {
	t.Helper()
	d := newStreamDecoder()
	for _, c := range chunks {
		if _, err := d.Feed("", c); err != nil {
			t.Fatalf("Feed: %v", err)
		}
	}
	if d.usage == nil {
		t.Fatal("no usage accumulated")
	}
	return *d.usage
}

func TestR47StreamUsageFieldPresenceMerge(t *testing.T) {
	u := feedChatUsageChunks(t, []string{
		`{"id":"c1","choices":[{"index":0,"delta":{"role":"assistant","content":"hi"},"finish_reason":null}],"usage":{"prompt_tokens":100,"completion_tokens":2,"prompt_tokens_details":{"cached_tokens":20}}}`,
		`{"id":"c1","choices":[{"index":0,"delta":{"content":" world"},"finish_reason":"stop"}],"usage":{"completion_tokens":40}}`,
		`{"id":"c1","choices":[],"usage":{"completion_tokens_details":{"reasoning_tokens":15}}}`,
	})
	if u.InputTokens != 80 || u.CacheReadTokens != 20 || u.OutputTokens != 40 || u.ReasoningTokens != 15 {
		t.Fatalf("merged usage wrong: %+v, want Input=80, CacheRead=20, Output=40, Reasoning=15", u)
	}
}

func TestR47StreamUsageExplicitZeroOverridesAndRecomputes(t *testing.T) {
	u := feedChatUsageChunks(t, []string{
		`{"id":"c1","choices":[{"index":0,"delta":{"content":"hi"},"finish_reason":null}],"usage":{"prompt_tokens":100,"completion_tokens":10,"prompt_tokens_details":{"cached_tokens":30}}}`,
		`{"id":"c1","choices":[],"usage":{"prompt_tokens_details":{"cached_tokens":0},"completion_tokens":0}}`,
	})
	// 显式 cached_tokens:0 生效且不能从旧别名复活；InputTokens = 100 - 0 = 100。
	if u.CacheReadTokens != 0 || u.InputTokens != 100 || u.OutputTokens != 0 {
		t.Fatalf("explicit zero usage merge wrong: %+v", u)
	}
}
