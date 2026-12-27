package anthropic

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR64SignatureOnlyThinkingKeepsThinkingKey(t *testing.T) {
	resp := &ir.Response{
		ID:    "msg_th1",
		Model: "m",
		Content: []ir.Block{
			{Type: ir.BlockThinking, Thinking: &ir.Thinking{Text: "", Signature: "sig-only", SignatureFrom: Name}},
		},
		StopReason: ir.StopEndTurn,
	}
	body, err := inboundCodec{}.EncodeResponse(resp)
	if err != nil {
		t.Fatalf("EncodeResponse: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	b0 := m["content"].([]any)[0].(map[string]any)
	if b0["thinking"] != "" {
		t.Fatalf("thinking key missing or wrong: %v", b0)
	}
	if b0["signature"] != "sig-only" {
		t.Fatalf("signature mismatch: %v", b0)
	}

	// 同族请求往返：thinking 空串 + 签名非空也须保留 thinking 键。
	reqBody := []byte(`{"model":"m","max_tokens":16,"messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"","signature":"sig-only"}]},{"role":"user","content":"ok"}]}`)
	rq, err := DecodeRequest(reqBody)
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	out, err := outboundCodec{}.EncodeRequest(rq)
	if err != nil {
		t.Fatalf("EncodeRequest: %v", err)
	}
	var wm map[string]any
	_ = json.Unmarshal(out, &wm)
	found := false
	for _, mAny := range wm["messages"].([]any) {
		for _, bAny := range mAny.(map[string]any)["content"].([]any) {
			b := bAny.(map[string]any)
			if b["type"] == "thinking" {
				found = true
				v, ok := b["thinking"]
				if !ok || v != "" || b["signature"] != "sig-only" {
					t.Fatalf("thinking block lost thinking key: %v", b)
				}
			}
		}
	}
	if !found {
		t.Fatalf("thinking block dropped from request: %s", out)
	}
}
