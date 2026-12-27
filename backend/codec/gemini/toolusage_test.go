package gemini

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// TestToolUsePromptTokensFoldIntoInput 工具结果回喂输入（toolUsePromptTokenCount）
// 官方定义是回喂给模型的输入 token，属于输入侧；按设计 §20.7.1 方案 A 并入
// 非缓存新鲜输入 InputTokens，OutputTokens 只含 candidates + thoughts，
// 从而 InputTokens + CacheReadTokens + OutputTokens == totalTokenCount。
func TestToolUsePromptTokensFoldIntoInput(t *testing.T) {
	body := []byte(`{"candidates":[{"index":0,"content":{"parts":[{"text":"ok"}]}}],` +
		`"usageMetadata":{"promptTokenCount":100,"cachedContentTokenCount":20,` +
		`"candidatesTokenCount":30,"thoughtsTokenCount":5,"toolUsePromptTokenCount":7,` +
		`"totalTokenCount":142}}`)
	resp, _, err := DecodeResponseLossy(body)
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	u := resp.Usage
	if u.InputTokens != 87 {
		t.Errorf("InputTokens = prompt 100 - cached 20 + toolUse 7 = 87, got %d", u.InputTokens)
	}
	if u.OutputTokens != 35 {
		t.Errorf("OutputTokens = candidates 30 + thoughts 5 = 35, got %d", u.OutputTokens)
	}
	if u.CacheReadTokens != 20 || u.ReasoningTokens != 5 {
		t.Errorf("cache/reasoning = %d/%d, want 20/5", u.CacheReadTokens, u.ReasoningTokens)
	}
	if got := u.InputTokens + u.CacheReadTokens + u.OutputTokens; got != 142 {
		t.Errorf("IR 输入+缓存+输出 = %d, 应等于官方 totalTokenCount 142", got)
	}

	// 经 Gemini 入站编码回 usageMetadata 后往返守恒，且线上四项和恒等式成立。
	ic := inboundCodec{}
	encBody, _, err := ic.EncodeResponseLossy(&ir.Response{
		StopReason: ir.StopEndTurn,
		Content:    []ir.Block{{Type: ir.BlockText, Text: "ok"}},
		Usage:      u,
	})
	if err != nil {
		t.Fatalf("inbound EncodeResponseLossy: %v", err)
	}
	var w wireResponse
	if err := json.Unmarshal(encBody, &w); err != nil || w.UsageMetadata == nil {
		t.Fatalf("decode encoded usage: %v", err)
	}
	wu := *w.UsageMetadata
	if wu.TotalTokenCount != wu.PromptTokenCount+wu.CandidatesTokenCount+
		wu.ToolUsePromptTokenCount+wu.ThoughtsTokenCount {
		t.Fatalf("线上 totalTokenCount 四项和不等: %+v", wu)
	}
	back, _, err := DecodeResponseLossy(encBody)
	if err != nil {
		t.Fatalf("roundtrip DecodeResponseLossy: %v", err)
	}
	if back.Usage.InputTokens != 87 || back.Usage.CacheReadTokens != 20 ||
		back.Usage.OutputTokens != 35 || back.Usage.ReasoningTokens != 5 {
		t.Fatalf("roundtrip usage = %+v, want in=87 cache=20 out=35 reason=5", back.Usage)
	}
}

// TestToolUsePromptTokensInStream 流式路径与非流式同口径。
func TestToolUsePromptTokensInStream(t *testing.T) {
	dec := newStreamDecoder()
	if _, err := dec.Feed("", `{"candidates":[{"content":{"parts":[{"text":"hi"}]},"finishReason":"STOP"}],`+
		`"usageMetadata":{"promptTokenCount":10,"cachedContentTokenCount":2,"candidatesTokenCount":10,"toolUsePromptTokenCount":4}}`); err != nil {
		t.Fatalf("Feed: %v", err)
	}
	var u *ir.Usage
	for _, ev := range dec.Finish() {
		if ev.Type == ir.EvMessageDelta && ev.Usage != nil {
			u = ev.Usage
		}
	}
	if u == nil {
		t.Fatalf("流式应带出 usage")
	}
	// InputTokens = 10 - 2 + 4 = 12，OutputTokens = 10（不含 toolUse 4）。
	if u.InputTokens != 12 || u.OutputTokens != 10 || u.CacheReadTokens != 2 {
		t.Errorf("流式 usage = %+v, want input=12 cache=2 output=10", *u)
	}
	if u.InputTokens+u.CacheReadTokens+u.OutputTokens != 24 { // 10 + 10 + 4 = 24
		t.Errorf("流式总账与官方四项和不等: %+v", *u)
	}
}

// TestGeminiUsageThoughtsClampedToOutput 异族 ReasoningTokens 大于 OutputTokens
// 时拆分也不得让重编码后的输出总量膨胀。
func TestGeminiUsageThoughtsClampedToOutput(t *testing.T) {
	u := encodeUsageMetadata(ir.Usage{InputTokens: 5, OutputTokens: 3, ReasoningTokens: 10}, "")
	if u == nil {
		t.Fatal("expected non-nil usage")
	}
	if u.CandidatesTokenCount+u.ThoughtsTokenCount != 3 || u.ThoughtsTokenCount != 3 {
		t.Fatalf("candidates+thoughts must equal OutputTokens=3, got %+v", u)
	}
}
