package codec_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r81EncodeUser(t *testing.T, proto, userID string) (map[string]any, []string, *ir.Request) {
	t.Helper()
	out, ok := codec.Outbound(proto)
	if !ok {
		t.Fatalf("no outbound codec for %s", proto)
	}
	req := &ir.Request{
		Model:     "gpt-4o",
		MaxTokens: 32,
		Messages:  []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
	}
	if userID != "" {
		req.Metadata = map[string]string{"user_id": userID}
	}
	b, notes, err := out.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := out.EncodeRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(plain, b) {
		t.Fatalf("%s: EncodeRequest and EncodeRequestLossy differ:\n%s\n%s", proto, plain, b)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m, notes, req
}

func TestR81OpenAIUserFieldLimit(t *testing.T) {
	long := strings.Repeat("u", 65)
	exact := strings.Repeat("u", 64)
	for _, proto := range []string{codec.ProtocolChatCompletions, codec.ProtocolResponses} {
		m, notes, req := r81EncodeUser(t, proto, long)
		if _, has := m["user"]; has {
			t.Errorf("%s: oversized user should be omitted, got %v", proto, m["user"])
		}
		if !strings.Contains(strings.Join(notes, "\n"), "dropped user") {
			t.Errorf("%s: expected dropped user note, got %v", proto, notes)
		}
		if req.Metadata["user_id"] != long {
			t.Errorf("%s: caller metadata mutated", proto)
		}
		ok, notes, _ := r81EncodeUser(t, proto, exact)
		if ok["user"] != exact {
			t.Errorf("%s: 64-char user should survive, got %v", proto, ok["user"])
		}
		if strings.Contains(strings.Join(notes, "\n"), "dropped user") {
			t.Errorf("%s: unexpected drop note for 64-char user: %v", proto, notes)
		}
	}
	// 多字节 UTF-8 也按字节计：22 个汉字 = 66 字节 > 64。
	mb := strings.Repeat("端", 22)
	m, _, _ := r81EncodeUser(t, codec.ProtocolChatCompletions, mb)
	if _, has := m["user"]; has {
		t.Errorf("multibyte user >64 bytes should be omitted")
	}
}

func TestR81NonOpenAITargetUserUnchanged(t *testing.T) {
	long := strings.Repeat("u", 100)
	// Anthropic metadata.user_id 不受 OpenAI 64 上限约束。
	aout, _ := codec.Outbound(codec.ProtocolAnthropic)
	req := &ir.Request{
		Model: "claude-sonnet-4-6", MaxTokens: 32, Metadata: map[string]string{"user_id": long},
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
	}
	ab, err := aout.EncodeRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(ab, []byte(long)) {
		t.Errorf("anthropic metadata.user_id should keep long id: %s", ab)
	}
	// 空字符串不报错也不写 user。
	m, notes, _ := r81EncodeUser(t, codec.ProtocolResponses, "")
	if _, has := m["user"]; has {
		t.Errorf("nil metadata should not write user")
	}
	if strings.Contains(strings.Join(notes, "\n"), "dropped user") {
		t.Errorf("unexpected drop note: %v", notes)
	}
}
