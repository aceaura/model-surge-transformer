// Placement: backend/codec/r299wb_cache_creation_alias_test.go (package codec_test)
// Run: go test ./codec -run TestR299WB -count=1 -v
package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r299wbAssertAnthropicUsage(t *testing.T, body []byte, wantIn, wantCR, wantCW, wantOut int64) {
	t.Helper()
	var w struct {
		Usage struct {
			InputTokens         int64 `json:"input_tokens"`
			CacheReadTokens     int64 `json:"cache_read_input_tokens"`
			CacheCreationTokens int64 `json:"cache_creation_input_tokens"`
			OutputTokens        int64 `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &w); err != nil {
		t.Fatalf("unmarshal anthropic body: %v", err)
	}
	if w.Usage.InputTokens != wantIn || w.Usage.CacheReadTokens != wantCR || w.Usage.CacheCreationTokens != wantCW || w.Usage.OutputTokens != wantOut {
		t.Fatalf("anthropic usage = in:%d cr:%d cw:%d out:%d, want in:%d cr:%d cw:%d out:%d (body=%s)",
			w.Usage.InputTokens, w.Usage.CacheReadTokens, w.Usage.CacheCreationTokens, w.Usage.OutputTokens,
			wantIn, wantCR, wantCW, wantOut, string(body))
	}
}

func r299wbEncodeAnthropic(t *testing.T, resp *ir.Response) []byte {
	t.Helper()
	ic, ok := codec.Inbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("no anthropic inbound codec")
	}
	b, err := ic.EncodeResponse(resp)
	if err != nil {
		t.Fatalf("EncodeResponse: %v", err)
	}
	return b
}

func r299wbDecodeStreamAgg(t *testing.T, proto, sse string) *ir.Response {
	t.Helper()
	oc, ok := codec.Outbound(proto)
	if !ok {
		t.Fatalf("no outbound codec %s", proto)
	}
	dec := oc.NewStreamDecoder()
	agg := &ir.Aggregator{}
	for _, chunk := range strings.Split(sse, "\n\n") {
		chunk = strings.TrimSpace(chunk)
		if chunk == "" || chunk == "data: [DONE]" {
			continue
		}
		evName, data := "", ""
		for _, ln := range strings.Split(chunk, "\n") {
			if strings.HasPrefix(ln, "event:") {
				evName = strings.TrimSpace(ln[6:])
			} else if strings.HasPrefix(ln, "data:") {
				data = strings.TrimSpace(ln[5:])
			}
		}
		if data == "" {
			continue
		}
		evs, err := dec.Feed(evName, data)
		if err != nil {
			t.Fatalf("stream Feed: %v", err)
		}
		for _, e := range evs {
			agg.Add(e)
		}
	}
	for _, e := range dec.Finish() {
		agg.Add(e)
	}
	return agg.Response()
}

const r299wbChatTopAliasNS = `{"id":"chatcmpl_WB","object":"chat.completion","created":1700000000,"model":"claude-sonnet-4-5","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":185,"completion_tokens":60,"total_tokens":245,"prompt_tokens_details":{"cached_tokens":120},"cache_creation_input_tokens":40}}`

const r299wbChatTopAliasSSE = `data: {"id":"chatcmpl_WB","object":"chat.completion.chunk","created":1700000000,"model":"claude-sonnet-4-5","choices":[{"index":0,"delta":{"role":"assistant","content":"ok"},"finish_reason":null}]}

data: {"id":"chatcmpl_WB","object":"chat.completion.chunk","created":1700000000,"model":"claude-sonnet-4-5","choices":[{"index":0,"delta":{},"finish_reason":null}],"usage":{"prompt_tokens":185,"prompt_tokens_details":{"cached_tokens":120},"cache_creation_input_tokens":40}}

data: {"id":"chatcmpl_WB","object":"chat.completion.chunk","created":1700000000,"model":"claude-sonnet-4-5","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"completion_tokens":60,"total_tokens":245}}

data: [DONE]
`

const r299wbRespTopAliasUsage = `"usage":{"input_tokens":185,"output_tokens":60,"total_tokens":245,"input_tokens_details":{"cached_tokens":120},"cache_creation_input_tokens":40}`

func TestR299WBChatCacheCreationInputTokensNS(t *testing.T) {
	oc, _ := codec.Outbound(codec.ProtocolChatCompletions)
	resp, err := oc.DecodeResponse([]byte(r299wbChatTopAliasNS))
	if err != nil {
		t.Fatal(err)
	}
	if resp.Usage.InputTokens != 25 || resp.Usage.CacheReadTokens != 120 || resp.Usage.CacheWriteTokens != 40 || resp.Usage.OutputTokens != 60 {
		t.Fatalf("IR usage = %+v, want In=25 CR=120 CW=40 Out=60", resp.Usage)
	}
	r299wbAssertAnthropicUsage(t, r299wbEncodeAnthropic(t, resp), 25, 120, 40, 60)
}

func TestR299WBChatCacheCreationInputTokensStreamSplitFrames(t *testing.T) {
	resp := r299wbDecodeStreamAgg(t, codec.ProtocolChatCompletions, r299wbChatTopAliasSSE)
	if resp.Usage.InputTokens != 25 || resp.Usage.CacheReadTokens != 120 || resp.Usage.CacheWriteTokens != 40 || resp.Usage.OutputTokens != 60 {
		t.Fatalf("stream IR usage = %+v, want In=25 CR=120 CW=40 Out=60", resp.Usage)
	}
	r299wbAssertAnthropicUsage(t, r299wbEncodeAnthropic(t, resp), 25, 120, 40, 60)
}

func TestR299WBResponsesCacheCreationInputTokensNSAndStream(t *testing.T) {
	oc, _ := codec.Outbound(codec.ProtocolResponses)
	nsBody := `{"id":"resp_WB","object":"response","created_at":1700000000,"model":"claude-sonnet-4-5","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok","annotations":[]}]}],` + r299wbRespTopAliasUsage + `}`
	nsResp, err := oc.DecodeResponse([]byte(nsBody))
	if err != nil {
		t.Fatal(err)
	}
	if nsResp.Usage.InputTokens != 25 || nsResp.Usage.CacheWriteTokens != 40 || nsResp.Usage.CacheReadTokens != 120 {
		t.Fatalf("responses NS IR usage = %+v, want In=25 CR=120 CW=40", nsResp.Usage)
	}
	r299wbAssertAnthropicUsage(t, r299wbEncodeAnthropic(t, nsResp), 25, 120, 40, 60)

	sse := "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_WB\",\"object\":\"response\",\"created_at\":1700000000,\"model\":\"claude-sonnet-4-5\",\"status\":\"in_progress\",\"output\":[]}}\n\n" +
		"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":" + `{"id":"resp_WB","object":"response","created_at":1700000000,"model":"claude-sonnet-4-5","status":"completed","output":[],"usage":{"input_tokens":185,"output_tokens":60,"total_tokens":245,"input_tokens_details":{"cached_tokens":120},"cache_creation_input_tokens":40}}` + "}\n\n"
	stResp := r299wbDecodeStreamAgg(t, codec.ProtocolResponses, sse)
	if stResp.Usage.InputTokens != 25 || stResp.Usage.CacheWriteTokens != 40 || stResp.Usage.CacheReadTokens != 120 {
		t.Fatalf("responses ST IR usage = %+v, want In=25 CR=120 CW=40", stResp.Usage)
	}
}

// Control 1: nested official cache_write_tokens keeps priority over the top-level Anthropic alias.
func TestR299WBNestedPriorityControl(t *testing.T) {
	oc, _ := codec.Outbound(codec.ProtocolChatCompletions)
	body := `{"id":"c1","object":"chat.completion","created":1700000000,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":185,"completion_tokens":60,"total_tokens":245,"prompt_tokens_details":{"cached_tokens":120,"cache_write_tokens":33},"cache_creation_input_tokens":40}}`
	resp, err := oc.DecodeResponse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if resp.Usage.InputTokens != 32 || resp.Usage.CacheWriteTokens != 33 || resp.Usage.CacheReadTokens != 120 {
		t.Fatalf("nested priority control failed: %+v", resp.Usage)
	}
}

// Control 2: explicit zero in a later frame clears earlier cache_creation_input_tokens alias in stream.
func TestR299WBExplicitZeroClearsAliasControl(t *testing.T) {
	sse := `data: {"id":"chatcmpl_WB2","object":"chat.completion.chunk","created":1700000000,"model":"m","choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":null}],"usage":{"prompt_tokens":185,"prompt_tokens_details":{"cached_tokens":120},"cache_creation_input_tokens":40}}` + "\n\n" +
		`data: {"id":"chatcmpl_WB2","object":"chat.completion.chunk","created":1700000000,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"completion_tokens":60,"total_tokens":245,"cache_creation_input_tokens":0}}` + "\n\n" +
		"data: [DONE]\n"
	// Pre-fix ignored both 40 and 0 so cache_write is 0 and fresh input is 65; post-fix 0 explicitly clears 40 -> same result.
	resp := r299wbDecodeStreamAgg(t, codec.ProtocolChatCompletions, sse)
	if resp.Usage.CacheWriteTokens != 0 || resp.Usage.InputTokens != 65 || resp.Usage.CacheReadTokens != 120 {
		t.Fatalf("explicit zero control expected CW=0 In=65 CR=120, got %+v", resp.Usage)
	}
}
