package gemini

import (
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestGeminiStreamFullCacheHitDoesNotDoubleCountPrompt(t *testing.T) {
	raw := "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"a\"}]}}],\"usageMetadata\":{\"promptTokenCount\":100,\"candidatesTokenCount\":2,\"totalTokenCount\":102}}\n\n" +
		"data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"b\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":100,\"candidatesTokenCount\":10,\"cachedContentTokenCount\":100,\"totalTokenCount\":110}}\n\n"
	resp := aggregateStream(t, raw)
	if resp.Usage.InputTokens != 0 || resp.Usage.CacheReadTokens != 100 || resp.Usage.OutputTokens != 10 {
		t.Errorf("full cache hit usage = %+v, want InputTokens=0 CacheRead=100 Output=10 (gross prompt 100, total 110)", resp.Usage)
	}
}

func TestGeminiStreamPartialUsageFrameKeepsOmittedPrompt(t *testing.T) {
	raw := "data: {\"usageMetadata\":{\"promptTokenCount\":120,\"cachedContentTokenCount\":30}}\n\n" +
		"data: {\"candidates\":[{\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"candidatesTokenCount\":40,\"thoughtsTokenCount\":5}}\n\n"
	resp := aggregateStream(t, raw)
	if resp.Usage.InputTokens != 90 || resp.Usage.CacheReadTokens != 30 {
		t.Errorf("partial usage frame merge = %+v, want InputTokens=90 CacheRead=30", resp.Usage)
	}
}

func TestGeminiStreamExplicitZeroThoughtsOverwrites(t *testing.T) {
	raw := "data: {\"usageMetadata\":{\"promptTokenCount\":50,\"candidatesTokenCount\":4,\"thoughtsTokenCount\":6}}\n\n" +
		"data: {\"candidates\":[{\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":50,\"candidatesTokenCount\":4,\"thoughtsTokenCount\":0}}\n\n"
	resp := aggregateStream(t, raw)
	var _ ir.Usage = resp.Usage
	if resp.Usage.ReasoningTokens != 0 || resp.Usage.OutputTokens != 4 {
		t.Errorf("explicit thoughtsTokenCount:0 must overwrite prior 6, got %+v", resp.Usage)
	}
}
