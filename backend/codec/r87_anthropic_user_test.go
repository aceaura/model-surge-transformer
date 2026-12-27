package codec_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r87EncodeAnthropicUser(t *testing.T, metadata map[string]string, safetyID string) (map[string]any, []string, *ir.Request) {
	t.Helper()
	out, ok := codec.Outbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("no anthropic outbound")
	}
	req := &ir.Request{
		Model:            "claude-sonnet-4-6",
		MaxTokens:        64,
		Metadata:         metadata,
		SafetyIdentifier: safetyID,
		Messages:         []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
	}
	b, notes, err := out.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := out.EncodeRequest(req)
	if err != nil || !bytes.Equal(plain, b) {
		t.Fatalf("EncodeRequest and EncodeRequestLossy differ: err=%v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m, notes, req
}

func r87WireUserID(m map[string]any) string {
	md, ok := m["metadata"].(map[string]any)
	if !ok {
		return ""
	}
	s, _ := md["user_id"].(string)
	return s
}

func TestR87AnthropicEmailUserIDOmitted(t *testing.T) {
	m, notes, req := r87EncodeAnthropicUser(t, map[string]string{"user_id": "alice.smith@example.com"}, "")
	if got := r87WireUserID(m); got != "" {
		t.Fatalf("email user_id must be omitted, got %q", got)
	}
	if _, hasMD := m["metadata"]; hasMD {
		t.Fatalf("empty metadata object should not be emitted: %v", m["metadata"])
	}
	if !strings.Contains(strings.Join(notes, "\n"), "dropped metadata.user_id") {
		t.Errorf("expected dropped metadata.user_id note, got %v", notes)
	}
	// 不回显邮箱明文，避免泄露 PII。
	if strings.Contains(strings.Join(notes, "\n"), "alice.smith@example.com") {
		t.Errorf("note must not echo PII: %v", notes)
	}
	if req.Metadata["user_id"] != "alice.smith@example.com" {
		t.Errorf("caller metadata mutated")
	}
}

func TestR87AnthropicPhoneUserIDOmitted(t *testing.T) {
	for _, ph := range []string{"+1 (415) 555-2671", "415-555-2671", "13800138000"} {
		m, _, _ := r87EncodeAnthropicUser(t, map[string]string{"user_id": ph}, "")
		if got := r87WireUserID(m); got != "" {
			t.Errorf("phone %q must be omitted, got %q", ph, got)
		}
	}
}

func TestR87AnthropicOpaqueUserIDKept(t *testing.T) {
	for _, id := range []string{"u1", "550e8400-e29b-41d4-a716-446655440000", strings.Repeat("u", 100), "user:12345-abc"} {
		m, notes, _ := r87EncodeAnthropicUser(t, map[string]string{"user_id": id}, "")
		if got := r87WireUserID(m); got != id {
			t.Errorf("opaque id %q should survive, got %q", id, got)
		}
		if strings.Contains(strings.Join(notes, "\n"), "metadata.user_id") {
			t.Errorf("unexpected note for opaque id %q: %v", id, notes)
		}
	}
}

func TestR87AnthropicInvalidUserIDFallsBackToValidSafetyIdentifier(t *testing.T) {
	m, _, _ := r87EncodeAnthropicUser(t, map[string]string{"user_id": "alice@example.org"}, "si-opaque-42")
	if got := r87WireUserID(m); got != "si-opaque-42" {
		t.Fatalf("expected fallback safety_identifier on wire, got %q", got)
	}
}

func TestR87AnthropicEmailSafetyIdentifierOmitted(t *testing.T) {
	m, notes, _ := r87EncodeAnthropicUser(t, nil, "bob@example.org")
	if got := r87WireUserID(m); got != "" {
		t.Fatalf("email safety_identifier must not reach metadata.user_id, got %q", got)
	}
	if !strings.Contains(strings.Join(notes, "\n"), "dropped safety_identifier") {
		t.Errorf("expected dropped safety_identifier note, got %v", notes)
	}
}

func TestR87NonEmailAtSignAndOtherProtocolUnaffected(t *testing.T) {
	if got := codec.SanitizeAnthropicUserID("id-with-at@sign"); got != "id-with-at@sign" {
		t.Errorf("non-email string containing @ must be preserved, got %q", got)
	}
	// OpenAI user 字段允许一般字符串（含邮箱），本规则只作用 Anthropic。
	out, ok := codec.Outbound(codec.ProtocolChatCompletions)
	if !ok {
		t.Fatal("no chat_completions outbound")
	}
	req := &ir.Request{
		Model:    "gpt-4o",
		Metadata: map[string]string{"user_id": "alice.smith@example.com"},
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
	}
	b, err := out.EncodeRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(b, []byte(`"user":"alice.smith@example.com"`)) {
		t.Fatalf("chat_completions user field should be unaffected, got %s", b)
	}
}
