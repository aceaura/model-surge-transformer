package responses

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestResponsesUsageAliasFallback(t *testing.T) {
	// prompt_tokens / completion_tokens / cache_creation_tokens / cache_read_input_tokens 别名
	body := `{"id":"r1","status":"completed","model":"m","output":[],` +
		`"usage":{"prompt_tokens":100,"completion_tokens":30,"total_tokens":130,` +
		`"cache_creation_tokens":20,"cache_read_input_tokens":10}}`
	resp, err := DecodeResponse([]byte(body))
	if err != nil {
		t.Fatalf("DecodeResponse: %v", err)
	}
	// 新鲜输入 = 100 - 10 - 20 = 70；输出 30
	if resp.Usage.InputTokens != 70 || resp.Usage.OutputTokens != 30 ||
		resp.Usage.CacheReadTokens != 10 || resp.Usage.CacheWriteTokens != 20 {
		t.Fatalf("alias usage mismatch: %+v", resp.Usage)
	}

	// 漏 output_tokens 时按 total_tokens - input_tokens 兜底
	body2 := `{"id":"r1","status":"completed","model":"m","output":[],` +
		`"usage":{"input_tokens":100,"total_tokens":150}}`
	resp2, err := DecodeResponse([]byte(body2))
	if err != nil {
		t.Fatalf("DecodeResponse body2: %v", err)
	}
	if resp2.Usage.OutputTokens != 50 {
		t.Fatalf("total-input output fallback = %d, want 50", resp2.Usage.OutputTokens)
	}

	// 规范键优先：别名键同时存在但规范键非零时不回退
	body3 := `{"id":"r1","status":"completed","model":"m","output":[],` +
		`"usage":{"input_tokens":80,"prompt_tokens":999,"output_tokens":12,"completion_tokens":888,"total_tokens":92}}`
	resp3, err := DecodeResponse([]byte(body3))
	if err != nil {
		t.Fatalf("DecodeResponse body3: %v", err)
	}
	if resp3.Usage.InputTokens != 80 || resp3.Usage.OutputTokens != 12 {
		t.Fatalf("canonical keys overridden by aliases: %+v", resp3.Usage)
	}

	// 出站编码不写出任何别名键
	u := renderUsage(resp3.Usage)
	raw, err := json.Marshal(u)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"prompt_tokens", "completion_tokens", "cache_read_input_tokens", "cache_read_tokens", "cache_creation_tokens"} {
		if strings.Contains(string(raw), `"`+k+`"`) {
			t.Fatalf("outbound usage leaked alias %s: %s", k, raw)
		}
	}
}
