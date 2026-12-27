package responses

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestResponsesStoreFalseDropsDanglingReasoningRef(t *testing.T) {
	// 只有摘要无密文 + rs_ ID（典型跨模型摘要续话或签名被剥）：不得发悬空 rs_ 引用。
	req := &ir.Request{
		Model: "gpt-5",
		Messages: []ir.Message{{Role: ir.RoleAssistant, Content: []ir.Block{
			{Type: ir.BlockThinking, Thinking: &ir.Thinking{Text: "摘要结论", ItemID: "rs_unpersisted", SignatureFrom: "anthropic", Signature: "anthropic-sig"}},
		}}},
	}
	body, err := EncodeRequest(req)
	if err != nil {
		t.Fatalf("EncodeRequest: %v", err)
	}
	s := string(body)
	if strings.Contains(s, "rs_unpersisted") {
		t.Fatalf("dangling rs_ id without encrypted_content leaked under store:false: %s", s)
	}
	if !strings.Contains(s, `"encrypted_content"`) && !strings.Contains(s, "摘要结论") {
		t.Fatalf("reasoning item content lost: %s", s)
	}
	var w struct {
		Store bool `json:"store"`
		Input []struct {
			Type string `json:"type"`
			ID   string `json:"id"`
		} `json:"input"`
	}
	if err := json.Unmarshal(body, &w); err != nil {
		t.Fatal(err)
	}
	if w.Store {
		t.Fatal("expected store:false")
	}
	for _, it := range w.Input {
		if it.Type == itemReasoning && it.ID != "" {
			t.Fatalf("unexpected id on ciphertext-less reasoning item: %+v", it)
		}
	}

	// 有密文 + rs_ ID：ID 与 encrypted_content 都必须保留（itemid_test.go 同口径）。
	req2 := &ir.Request{
		Model: "gpt-5",
		Messages: []ir.Message{{Role: ir.RoleAssistant, Content: []ir.Block{
			{Type: ir.BlockThinking, Thinking: &ir.Thinking{Text: "s", ItemID: "rs_withcipher", Signature: "gAAAACipher", SignatureFrom: Name}},
		}}},
	}
	b2, err := EncodeRequest(req2)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b2), `"id":"rs_withcipher"`) || !strings.Contains(string(b2), `"encrypted_content":"gAAAACipher"`) {
		t.Fatalf("paired id + encrypted_content must survive: %s", b2)
	}
}
