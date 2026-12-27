package codec_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR84GeminiContentsNeverEmptiedByEmptyTextFilter(t *testing.T) {
	out, ok := codec.Outbound(codec.ProtocolGemini)
	if !ok {
		t.Fatal("no gemini outbound")
	}
	for _, tc := range []struct {
		name string
		msgs []ir.Message
	}{
		{"empty_nil_messages", nil},
		{"only_empty_text", []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: ""}}}}},
		{"several_empty_text", []ir.Message{
			{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: ""}}},
			{Role: ir.RoleAssistant, Content: []ir.Block{{Type: ir.BlockText, Text: ""}}},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := &ir.Request{Model: "gemini-2.5-flash", MaxTokens: 128, Messages: tc.msgs}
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
			contents, ok := m["contents"].([]any)
			if !ok || len(contents) != 1 {
				t.Fatalf("expected 1 fallback content, got %v", m["contents"])
			}
			c0 := contents[0].(map[string]any)
			if c0["role"] != "user" {
				t.Errorf("role: got %v, want user", c0["role"])
			}
			parts := c0["parts"].([]any)
			if len(parts) != 1 || parts[0].(map[string]any)["text"] != codec.ConversationPlaceholder {
				t.Errorf("unexpected placeholder parts: %v", parts)
			}
		})
	}
}
