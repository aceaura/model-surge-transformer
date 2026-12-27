package gemini

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

const r174SnakeNonStream = `{"candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]},"finishReason":"STOP"}],"usage_metadata":{"prompt_token_count":100,"candidates_token_count":7,"cached_content_token_count":30,"thoughts_token_count":3,"total_token_count":110}}`

func TestR174NonStreamOuterAndInnerSnakeCaseUsage(t *testing.T) {
	resp, err := DecodeResponse([]byte(r174SnakeNonStream))
	if err != nil {
		t.Fatalf("DecodeResponse: %v", err)
	}
	if resp.Usage.InputTokens != 70 || resp.Usage.CacheReadTokens != 30 || resp.Usage.OutputTokens != 10 || resp.Usage.ReasoningTokens != 3 {
		t.Errorf("usage = %+v, want freshInput=70 cache=30 output=10 reasoning=3", resp.Usage)
	}
	out, err := (inboundCodec{}).EncodeResponse(resp)
	if err != nil {
		t.Fatalf("EncodeResponse: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	if _, hasSnake := m["usage_metadata"]; hasSnake {
		t.Errorf("outbound must stay camelCase, got usage_metadata: %s", out)
	}
	um, _ := m["usageMetadata"].(map[string]any)
	if um == nil || um["promptTokenCount"] != float64(100) {
		t.Errorf("outbound usageMetadata.promptTokenCount wrong: %s", out)
	}
}

func TestR174StreamUsageSnakeCaseVariants(t *testing.T) {
	cases := map[string]string{
		"both_snake":  `{"candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]},"finishReason":"STOP"}],"usage_metadata":{"prompt_token_count":100,"candidates_token_count":7,"cached_content_token_count":30,"thoughts_token_count":3,"total_token_count":110}}`,
		"outer_camel": `{"candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]},"finishReason":"STOP"}],"usageMetadata":{"prompt_token_count":100,"candidates_token_count":7,"cached_content_token_count":30,"thoughts_token_count":3,"total_token_count":110}}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			dec := newStreamDecoder()
			scanner := codec.NewFrameScanner(strings.NewReader("data: " + body + "\n\n"))
			var agg ir.Aggregator
			for scanner.Scan() {
				f := scanner.Frame()
				evs, err := dec.Feed(f.Event, f.Data)
				if err != nil {
					t.Fatalf("Feed: %v", err)
				}
				for _, ev := range evs {
					agg.Add(ev)
				}
			}
			for _, ev := range dec.Finish() {
				agg.Add(ev)
			}
			u := agg.Response().Usage
			if u.InputTokens != 70 || u.CacheReadTokens != 30 || u.OutputTokens != 10 || u.ReasoningTokens != 3 {
				t.Errorf("stream usage = %+v, want 70/30/10 reasoning=3", u)
			}
		})
	}
}

func TestR174StreamMultiFrameSnakeCaseSnapshotMerge(t *testing.T) {
	raw := `data: {"usage_metadata":{"prompt_token_count":100,"candidates_token_count":0}}

data: {"candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]},"finishReason":"STOP"}],"usage_metadata":{"candidates_token_count":7,"thoughts_token_count":3,"total_token_count":110}}

`
	resp := aggregateStream(t, raw)
	if resp.Usage.InputTokens != 100 || resp.Usage.OutputTokens != 10 || resp.Usage.ReasoningTokens != 3 {
		t.Errorf("merged multi-frame snake usage = %+v, want input=100 output=10 reasoning=3", resp.Usage)
	}
}

func TestR174UsageCamelCaseWinsIncludingExplicitZero(t *testing.T) {
	var u wireUsage
	if err := json.Unmarshal([]byte(`{"promptTokenCount":0,"prompt_token_count":999,"candidatesTokenCount":5,"serviceTier":"flex","service_tier":"priority","thoughtsTokenCount":0,"thoughts_token_count":88}`), &u); err != nil {
		t.Fatal(err)
	}
	if u.PromptTokenCount != 0 || u.CandidatesTokenCount != 5 || u.ThoughtsTokenCount != 0 || u.ServiceTier != "flex" {
		t.Errorf("wireUsage camel priority failed: %+v", u)
	}
	// 显式 null 的 camelCase 键回落 snake_case（protojson 解析 null 等价未设置）。
	var u2 wireUsage
	if err := json.Unmarshal([]byte(`{"promptTokenCount":null,"prompt_token_count":42}`), &u2); err != nil {
		t.Fatal(err)
	}
	if u2.PromptTokenCount != 42 {
		t.Errorf("null camelCase should fall back to snake_case, got %+v", u2)
	}
	var r wireResponse
	if err := json.Unmarshal([]byte(`{"usageMetadata":{"promptTokenCount":50},"usage_metadata":{"promptTokenCount":777}}`), &r); err != nil {
		t.Fatal(err)
	}
	if r.UsageMetadata == nil || r.UsageMetadata.PromptTokenCount != 50 {
		t.Errorf("outer camelCase priority failed: %+v", r.UsageMetadata)
	}
	var mc wireModalityTokenCount
	if err := json.Unmarshal([]byte(`{"modality":"TEXT","tokenCount":0,"token_count":999}`), &mc); err != nil {
		t.Fatal(err)
	}
	if mc.TokenCount != 0 {
		t.Errorf("tokenCount explicit zero must win over token_count: %+v", mc)
	}
	var mc2 wireModalityTokenCount
	if err := json.Unmarshal([]byte(`{"modality":"TEXT","token_count":17}`), &mc2); err != nil {
		t.Fatal(err)
	}
	if mc2.TokenCount != 17 {
		t.Errorf("token_count fallback failed: %+v", mc2)
	}
}

func TestR174WireErrorCoexistsWithSnakeUsage(t *testing.T) {
	var r wireResponse
	if err := json.Unmarshal([]byte(`{"error":{"code":429,"message":"quota","status":"RESOURCE_EXHAUSTED"},"usage_metadata":{"prompt_token_count":5}}`), &r); err != nil {
		t.Fatal(err)
	}
	if r.Error == nil || r.Error.Message != "quota" || r.UsageMetadata == nil || r.UsageMetadata.PromptTokenCount != 5 {
		t.Errorf("wireResponse error/usage decode drifted: %+v", r)
	}
}
