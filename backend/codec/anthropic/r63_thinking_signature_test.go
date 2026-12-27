package anthropic

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR63ThinkingSignatureKeyAlwaysWrittenOnResponse(t *testing.T) {
	resp := &ir.Response{
		ID:    "msg_sig1",
		Model: "m",
		Content: []ir.Block{
			{Type: ir.BlockThinking, Thinking: &ir.Thinking{Text: "foreign think", SignatureFrom: codec.ProtocolChatCompletions}},
			{Type: ir.BlockText, Text: "body"},
		},
		StopReason: ir.StopEndTurn,
		Usage:      ir.Usage{InputTokens: 1, OutputTokens: 2},
	}
	body, err := inboundCodec{}.EncodeResponse(resp)
	if err != nil {
		t.Fatalf("EncodeResponse: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	content := m["content"].([]any)
	th := content[0].(map[string]any)
	if th["type"] != "thinking" {
		t.Fatalf("block 0 = %v, want thinking", th)
	}
	sig, ok := th["signature"]
	if !ok || sig != "" {
		t.Fatalf("thinking block missing signature key or wrong value: %v", th)
	}
	tb := content[1].(map[string]any)
	if _, polluted := tb["signature"]; polluted {
		t.Fatalf("text block polluted with signature key: %v", tb)
	}
}

func TestR63ThinkingSignatureKeyInRequestAndDecode(t *testing.T) {
	req := &ir.Request{
		Model:     "m",
		MaxTokens: 16,
		Messages: []ir.Message{{
			Role: ir.RoleAssistant,
			Content: []ir.Block{
				{Type: ir.BlockThinking, Thinking: &ir.Thinking{Text: "t", Signature: "sig-123", SignatureFrom: Name}},
			},
		}, {
			Role:    ir.RoleUser,
			Content: []ir.Block{{Type: ir.BlockText, Text: "next"}},
		}},
	}
	body, err := outboundCodec{}.EncodeRequest(req)
	if err != nil {
		t.Fatalf("EncodeRequest: %v", err)
	}
	dec, err := DecodeRequest(body)
	if err != nil {
		t.Fatalf("DecodeRequest roundtrip: %v", err)
	}
	foundSig := false
	for _, m := range dec.Messages {
		for _, blk := range m.Content {
			if blk.Thinking != nil && blk.Thinking.Signature == "sig-123" {
				foundSig = true
			}
		}
	}
	if !foundSig {
		t.Fatalf("signature lost in roundtrip: %+v (wire=%s)", dec.Messages, string(body))
	}

	// 同族带空签名入站 -> 出站请求仍带 signature 键
	bodyNoSig := []byte(`{"model":"m","max_tokens":16,"messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"h","signature":""}]}]}`)
	reqNS, err := DecodeRequest(bodyNoSig)
	if err != nil {
		t.Fatalf("DecodeRequest no-sig: %v", err)
	}
	out, err := outboundCodec{}.EncodeRequest(reqNS)
	if err != nil {
		t.Fatalf("EncodeRequest no-sig: %v", err)
	}
	var wm map[string]any
	_ = json.Unmarshal(out, &wm)
	foundKey := false
	for _, mAny := range wm["messages"].([]any) {
		for _, bAny := range mAny.(map[string]any)["content"].([]any) {
			b := bAny.(map[string]any)
			if b["type"] == "thinking" {
				if _, ok := b["signature"]; ok {
					foundKey = true
				} else {
					t.Fatalf("outbound thinking request block missing signature key: %v", b)
				}
			}
		}
	}
	if !foundKey {
		t.Fatalf("no thinking block emitted in %s", string(out))
	}
}
