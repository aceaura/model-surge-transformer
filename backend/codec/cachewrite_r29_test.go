package codec_test

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
)

func TestR29CacheWriteSubsetRoundTrip(t *testing.T) {
	// OpenAI prompt_tokens 含缓存命中与缓存写入两个子集：
	// prompt=125 = fresh 70 + cached 30 + cache_write 25。
	chatBody := []byte(`{"id":"c1","object":"chat.completion","created":1700000000,"model":"m",` +
		`"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],` +
		`"usage":{"prompt_tokens":125,"completion_tokens":20,"total_tokens":145,` +
		`"prompt_tokens_details":{"cached_tokens":30,"cache_write_tokens":25}}}`)

	oc, _ := codec.Outbound(codec.ProtocolChatCompletions)
	resp, err := oc.DecodeResponse(chatBody)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Usage.InputTokens != 70 || resp.Usage.CacheReadTokens != 30 || resp.Usage.CacheWriteTokens != 25 {
		t.Fatalf("OpenAI decode must subtract cache write subset: %+v", resp.Usage)
	}

	// 编码回 OpenAI：prompt_tokens 与 total_tokens 加回 CacheWrite，往返总量守恒。
	icChat, _ := codec.Inbound(codec.ProtocolChatCompletions)
	outChat, err := icChat.EncodeResponse(resp)
	if err != nil {
		t.Fatal(err)
	}
	var chatU struct {
		Usage struct {
			PromptTokens int64 `json:"prompt_tokens"`
			TotalTokens  int64 `json:"total_tokens"`
		} `json:"usage"`
	}
	_ = json.Unmarshal(outChat, &chatU)
	if chatU.Usage.PromptTokens != 125 || chatU.Usage.TotalTokens != 145 {
		t.Fatalf("OpenAI encode must add back CacheWrite: %s", outChat)
	}

	// 编码到 Anthropic：input_tokens 保持新鲜 70，cache_creation_input_tokens=25，不双算。
	icAnth, _ := codec.Inbound(codec.ProtocolAnthropic)
	outAnth, err := icAnth.EncodeResponse(resp)
	if err != nil {
		t.Fatal(err)
	}
	var anthU struct {
		Usage struct {
			InputTokens            int64 `json:"input_tokens"`
			CacheReadInputTokens   int64 `json:"cache_read_input_tokens"`
			CacheCreationInputToks int64 `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	}
	_ = json.Unmarshal(outAnth, &anthU)
	if anthU.Usage.InputTokens != 70 || anthU.Usage.CacheReadInputTokens != 30 || anthU.Usage.CacheCreationInputToks != 25 {
		t.Fatalf("Anthropic input_tokens must stay fresh 70 (no cache write double count): %s", outAnth)
	}

	// 编码到 Gemini：promptTokenCount/totalTokenCount 加回 CacheWrite。
	icGem, _ := codec.Inbound(codec.ProtocolGemini)
	outGem, err := icGem.EncodeResponse(resp)
	if err != nil {
		t.Fatal(err)
	}
	var gemU struct {
		Usage struct {
			PromptTokenCount int64 `json:"promptTokenCount"`
			TotalTokenCount  int64 `json:"totalTokenCount"`
		} `json:"usageMetadata"`
	}
	_ = json.Unmarshal(outGem, &gemU)
	if gemU.Usage.PromptTokenCount != 125 || gemU.Usage.TotalTokenCount != 145 {
		t.Fatalf("Gemini promptTokenCount/totalTokenCount must include CacheWrite: %s", outGem)
	}

	// Responses 非流式同样减/加 CacheWrite。
	ocR, _ := codec.Outbound(codec.ProtocolResponses)
	rResp, err := ocR.DecodeResponse([]byte(`{"id":"r1","object":"response","model":"m","status":"completed",` +
		`"output":[],"usage":{"input_tokens":125,"output_tokens":20,"total_tokens":145,` +
		`"input_tokens_details":{"cached_tokens":30,"cache_write_tokens":25}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if rResp.Usage.InputTokens != 70 || rResp.Usage.CacheWriteTokens != 25 {
		t.Fatalf("Responses decode must subtract CacheWrite subset: %+v", rResp.Usage)
	}
	icR, _ := codec.Inbound(codec.ProtocolResponses)
	outR, err := icR.EncodeResponse(rResp)
	if err != nil {
		t.Fatal(err)
	}
	var rU struct {
		Usage struct {
			InputTokens int64 `json:"input_tokens"`
			TotalTokens int64 `json:"total_tokens"`
		} `json:"usage"`
	}
	_ = json.Unmarshal(outR, &rU)
	if rU.Usage.InputTokens != 125 || rU.Usage.TotalTokens != 145 {
		t.Fatalf("Responses encode must add back CacheWrite: %s", outR)
	}

	// 不自洽上游钳到 0，不出负数。
	clampBody := []byte(`{"id":"c2","object":"chat.completion","created":1,"model":"m",` +
		`"choices":[{"index":0,"message":{"role":"assistant","content":"x"},"finish_reason":"stop"}],` +
		`"usage":{"prompt_tokens":20,"completion_tokens":5,"total_tokens":25,` +
		`"prompt_tokens_details":{"cached_tokens":30,"cache_write_tokens":25}}}`)
	cResp, err := oc.DecodeResponse(clampBody)
	if err != nil {
		t.Fatal(err)
	}
	if cResp.Usage.InputTokens != 0 {
		t.Fatalf("inconsistent prompt_tokens must clamp InputTokens to 0, got %d", cResp.Usage.InputTokens)
	}
}
