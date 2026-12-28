package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r281vaLossyRequest(t *testing.T, proto string, req *ir.Request) ([]byte, []string, []byte) {
	t.Helper()
	oc, ok := codec.Outbound(proto)
	if !ok {
		t.Fatalf("outbound %q missing", proto)
	}
	le, ok := oc.(codec.LossyEncoder)
	if !ok {
		t.Fatalf("outbound %q is not LossyEncoder", proto)
	}
	body, notes, err := le.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("%s EncodeRequestLossy: %v", proto, err)
	}
	plain, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("%s EncodeRequest: %v", proto, err)
	}
	return body, notes, plain
}

func r281vaRequestWithSafety(id string) *ir.Request {
	return &ir.Request{
		Model:     "gpt-4o",
		MaxTokens: 16,
		Messages: []ir.Message{{
			Role:    ir.RoleUser,
			Content: []ir.Block{{Type: ir.BlockText, Text: "ping"}},
		}},
		SafetyIdentifier: id,
	}
}

// OpenAI 官方 safety_identifier 上限 128 字符：超限静默透传会被上游 400 拒绝，
// 仓库对 >64 的 user 已采用「省略 + 有损注记」口径，safety_identifier 应同口径处理。
func TestR281VASafetyIdentifierOverLimitDropped(t *testing.T) {
	for _, proto := range []string{codec.ProtocolChatCompletions, codec.ProtocolResponses} {
		for _, n := range []int{129, 200} {
			id := strings.Repeat("u", n)
			req := r281vaRequestWithSafety(id)
			body, notes, plain := r281vaLossyRequest(t, proto, req)
			var m map[string]any
			if err := json.Unmarshal(body, &m); err != nil {
				t.Fatalf("%s body not json: %v", proto, err)
			}
			if v, ok := m["safety_identifier"]; ok {
				t.Errorf("%s emitted oversized safety_identifier (len=%d): key present (len(val)=%d)", proto, n, len(v.(string)))
			}
			joined := strings.Join(notes, "; ")
			if !strings.Contains(joined, "safety_identifier") {
				t.Errorf("%s oversized safety_identifier dropped without loss note: notes=%q", proto, joined)
			}
			if strings.Contains(joined, id) {
				t.Errorf("%s loss note leaked full sensitive identifier value", proto)
			}
			if string(plain) != string(body) {
				t.Errorf("%s EncodeRequest != EncodeRequestLossy for oversized safety_identifier", proto)
			}
			if req.SafetyIdentifier != id {
				t.Errorf("%s caller request SafetyIdentifier was mutated", proto)
			}
		}
	}
}

// 正向对照：恰好 128 字符（边界内）与短标识照常透传且不报 safety_identifier 注记；
// 超过 128 发往 Anthropic 的同族借位语义与 Gemini 既有无槽位注记不被误改。
func TestR281VASafetyIdentifierBoundaryControls(t *testing.T) {
	boundary := strings.Repeat("b", 128)
	for _, proto := range []string{codec.ProtocolChatCompletions, codec.ProtocolResponses} {
		for _, id := range []string{"short-safety-id", boundary} {
			body, notes, plain := r281vaLossyRequest(t, proto, r281vaRequestWithSafety(id))
			var m map[string]any
			if err := json.Unmarshal(body, &m); err != nil {
				t.Fatalf("%s body not json: %v", proto, err)
			}
			if m["safety_identifier"] != id {
				t.Errorf("%s in-limit safety_identifier not preserved (len=%d)", proto, len(id))
			}
			if strings.Contains(strings.Join(notes, "; "), "safety_identifier") {
				t.Errorf("%s in-limit safety_identifier got unexpected loss note: %v", proto, notes)
			}
			if string(plain) != string(body) {
				t.Errorf("%s EncodeRequest != EncodeRequestLossy for in-limit value", proto)
			}
		}
	}
	// 无槽位的 Gemini 原本就报 safety_identifier 丢弃注记，跨族注记行为保持。
	_, gemNotes, _ := r281vaLossyRequest(t, codec.ProtocolGemini, r281vaRequestWithSafety(strings.Repeat("u", 129)))
	if !strings.Contains(strings.Join(gemNotes, "; "), "safety_identifier") {
		t.Errorf("gemini missing-slot safety_identifier note regressed: %v", gemNotes)
	}
}
