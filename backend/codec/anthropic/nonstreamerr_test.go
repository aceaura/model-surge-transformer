package anthropic

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// 部分中转会把 Anthropic type:error 信封装在 HTTP 200 非流式响应里发出来。
// DecodeResponse 必须按错误返回，不能伪造成空 end_turn 成功消息。
func TestDecodeResponseRejectsErrorEnvelope(t *testing.T) {
	resp, err := DecodeResponse([]byte(`{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`))
	if err == nil || resp != nil {
		t.Fatalf("type:error envelope decoded as success: %+v err=%v", resp, err)
	}
	ie, ok := err.(*ir.Error)
	if !ok {
		t.Fatalf("want *ir.Error, got %T", err)
	}
	if ie.StatusCode != 529 || !strings.Contains(ie.Message, "Overloaded") {
		t.Errorf("overloaded error classification wrong: status=%d msg=%q", ie.StatusCode, ie.Message)
	}

	resp2, err2 := DecodeResponse([]byte(`{"error":{"type":"rate_limit_error","message":"slow down"}}`))
	if err2 == nil || resp2 != nil {
		t.Fatalf("top-level error envelope without type decoded as success: %+v err=%v", resp2, err2)
	}
	ie2, ok := err2.(*ir.Error)
	if !ok || ie2.Kind != ir.ErrRateLimit || !strings.Contains(ie2.Message, "slow down") {
		t.Fatalf("rate_limit classification wrong: %+v", err2)
	}
}
