package codec_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR83GeminiEmptyTextPartsSkipped(t *testing.T) {
	out, ok := codec.Outbound(codec.ProtocolGemini)
	if !ok {
		t.Fatal("no gemini outbound")
	}
	req := &ir.Request{
		Model:     "gemini-2.5-flash",
		MaxTokens: 256,
		Messages: []ir.Message{
			{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: ""}, {Type: ir.BlockText, Text: "keep me"}}},
			{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: ""}}},
		},
	}
	b, _, err := out.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := out.EncodeRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(plain, b) {
		t.Fatalf("EncodeRequest and EncodeRequestLossy differ:\n%s\n%s", plain, b)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	contents := m["contents"].([]any)
	// 纯空文本消息整则跳过；非空消息只保留非空 part。
	if len(contents) != 1 {
		t.Fatalf("expected 1 content, got %d: %s", len(contents), b)
	}
	parts := contents[0].(map[string]any)["parts"].([]any)
	if len(parts) != 1 || parts[0].(map[string]any)["text"] != "keep me" {
		t.Errorf("unexpected parts: %v", parts)
	}
	// 调用方 IR 未被改动。
	if len(req.Messages) != 2 || len(req.Messages[0].Content) != 2 {
		t.Errorf("caller messages mutated")
	}
}
