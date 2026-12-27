package chatcompletions

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestChatUsageAlwaysWritesThreeRequiredCounters(t *testing.T) {
	resp := &ir.Response{
		ID: "chatcmpl-zero", Model: "gpt-4.1", StopReason: ir.StopEndTurn,
		Content: []ir.Block{{Type: ir.BlockText, Text: ""}},
		Usage:   ir.Usage{InputTokens: 8, OutputTokens: 0},
	}
	body, err := EncodeResponse(resp)
	if err != nil {
		t.Fatalf("EncodeResponse: %v", err)
	}
	var w map[string]any
	if err := json.Unmarshal(body, &w); err != nil {
		t.Fatal(err)
	}
	u, ok := w["usage"].(map[string]any)
	if !ok {
		t.Fatalf("usage missing or not object: %s", body)
	}
	for _, k := range []string{"prompt_tokens", "completion_tokens", "total_tokens"} {
		v, present := u[k]
		if !present {
			t.Fatalf("required usage key %s missing: %s", k, body)
		}
		if _, isNum := v.(float64); !isNum {
			t.Fatalf("usage key %s not a number: %v", k, v)
		}
	}
	if u["completion_tokens"] != float64(0) || u["prompt_tokens"] != float64(8) {
		t.Fatalf("unexpected usage values: %v", u)
	}

	// 全零 usage 经 renderUsage 编码后同样三键齐全（流式 chunk 末帧同路径）。
	ub, err := json.Marshal(renderUsage(ir.Usage{}))
	if err != nil {
		t.Fatal(err)
	}
	var um map[string]any
	if err := json.Unmarshal(ub, &um); err != nil {
		t.Fatal(err)
	}
	if len(um) < 3 || um["prompt_tokens"] == nil || um["completion_tokens"] == nil || um["total_tokens"] == nil {
		t.Fatalf("renderUsage zero omitted required counters: %s", ub)
	}
}
