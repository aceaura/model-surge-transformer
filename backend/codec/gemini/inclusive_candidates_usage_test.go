package gemini

import (
	"encoding/json"
	"testing"
)

const r173InclusiveBody = `{"candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":100,"candidatesTokenCount":50,"thoughtsTokenCount":20,"totalTokenCount":150}}`

func TestGeminiInclusiveCandidatesNotDoubleCountedNonStream(t *testing.T) {
	resp, err := DecodeResponse([]byte(r173InclusiveBody))
	if err != nil {
		t.Fatalf("DecodeResponse: %v", err)
	}
	if resp.Usage.InputTokens != 100 || resp.Usage.OutputTokens != 50 || resp.Usage.ReasoningTokens != 20 {
		t.Fatalf("usage = %+v, want input=100 output=50 reasoning=20", resp.Usage)
	}
	out, _, err := (inboundCodec{}).EncodeResponseLossy(resp)
	if err != nil {
		t.Fatalf("EncodeResponseLossy: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	um := m["usageMetadata"].(map[string]any)
	// 归一化为官方排他式：candidates(30) + thoughts(20) = 50 输出，total 仍为 150。
	if um["candidatesTokenCount"] != float64(30) || um["thoughtsTokenCount"] != float64(20) || um["totalTokenCount"] != float64(150) {
		t.Errorf("re-encoded usageMetadata = %v, want candidates=30 thoughts=20 total=150", um)
	}
}

func TestGeminiInclusiveCandidatesInStreamCrossProtocols(t *testing.T) {
	raw := "event: message\ndata: " + r173InclusiveBody + "\n\n"
	resp := aggregateStream(t, raw)
	if resp.Usage.OutputTokens != 50 || resp.Usage.ReasoningTokens != 20 || resp.Usage.InputTokens != 100 {
		t.Errorf("stream aggregated usage = %+v, want input=100 output=50 reasoning=20", resp.Usage)
	}
}

func TestGeminiExclusiveCandidatesStillAddsThoughts(t *testing.T) {
	body := `{"candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":100,"candidatesTokenCount":30,"thoughtsTokenCount":5,"totalTokenCount":135}}`
	resp, err := DecodeResponse([]byte(body))
	if err != nil {
		t.Fatalf("DecodeResponse: %v", err)
	}
	if resp.Usage.OutputTokens != 35 || resp.Usage.ReasoningTokens != 5 {
		t.Errorf("exclusive usage = %+v, want output=35 reasoning=5", resp.Usage)
	}
}

func TestGeminiTotalTokenCountOmittedOrZeroNeverGuessedInclusive(t *testing.T) {
	body := `{"candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":100,"candidatesTokenCount":50,"thoughtsTokenCount":20}}`
	resp, err := DecodeResponse([]byte(body))
	if err != nil {
		t.Fatalf("DecodeResponse: %v", err)
	}
	if resp.Usage.OutputTokens != 70 {
		t.Errorf("output without totalTokenCount = %d, want 70 (no guess)", resp.Usage.OutputTokens)
	}
}

func TestGeminiInclusiveGuardRejectsThoughtsExceedingCandidates(t *testing.T) {
	body := `{"candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":100,"candidatesTokenCount":10,"thoughtsTokenCount":20,"totalTokenCount":110}}`
	resp, err := DecodeResponse([]byte(body))
	if err != nil {
		t.Fatalf("DecodeResponse: %v", err)
	}
	// total(110) == prompt(100)+candidates(10)，但 thoughts(20) > candidates(10)，
	// guard 须拒绝 inclusive 以免输出(10)小于推理子集(20)，仍按 10+20=30 计算。
	if resp.Usage.OutputTokens != 30 {
		t.Errorf("inclusive branch entered with thoughts > candidates: %+v", resp.Usage)
	}
	if _, _, err := (inboundCodec{}).EncodeResponseLossy(resp); err != nil {
		t.Fatalf("EncodeResponseLossy: %v", err)
	}
}
