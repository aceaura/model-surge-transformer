package responses_test

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r213EncodeInput(t *testing.T, req *ir.Request) []map[string]any {
	t.Helper()
	oc, ok := codec.Outbound("responses")
	if !ok {
		t.Fatal("responses outbound missing")
	}
	body, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("EncodeRequest: %v", err)
	}
	var parsed struct {
		Input []map[string]any `json:"input"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		t.Fatalf("unmarshal: %v (%s)", err, body)
	}
	return parsed.Input
}

func TestR213AssistantMessageWithIDWritesCompletedStatus(t *testing.T) {
	ic, _ := codec.Inbound("responses")
	inBody := []byte(`{"model":"gpt-5","input":[{"type":"message","role":"user","id":"msg_aaa","content":[{"type":"input_text","text":"hi"}]},{"type":"message","id":"msg_bbb","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok"}]}]}`)
	ireq, err := ic.DecodeRequest(inBody)
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	items := r213EncodeInput(t, ireq)
	var sawAsst bool
	for _, it := range items {
		if it["role"] == "user" {
			if _, has := it["status"]; has {
				t.Errorf("user message must not carry status: %v", it)
			}
		}
		if it["role"] == "assistant" && it["id"] == "msg_bbb" {
			sawAsst = true
			if got := it["status"]; got != "completed" {
				t.Errorf("assistant item with id status=%v want completed (%v)", got, it)
			}
		}
	}
	if !sawAsst {
		t.Fatalf("assistant item msg_bbb missing: %v", items)
	}
}

func TestR213AssistantPlaceholderWithIDKeepsStatus(t *testing.T) {
	req := &ir.Request{
		Model:     "gpt-5",
		MaxTokens: 64,
		Messages: []ir.Message{{
			Role:   ir.RoleAssistant,
			ItemID: "msg_p1",
			Content: []ir.Block{{
				Type: ir.BlockAudio, Media: &ir.Media{MediaType: "audio/pcm", Data: "AAAA"},
			}},
		}},
	}
	items := r213EncodeInput(t, req)
	var saw bool
	for _, it := range items {
		if it["role"] == "assistant" && it["type"] == "message" {
			saw = true
			if got := it["status"]; got != "completed" {
				t.Errorf("placeholder assistant item status=%v want completed (%v)", got, it)
			}
		}
	}
	if !saw {
		t.Fatalf("assistant placeholder item missing: %v", items)
	}
}

func TestR213NoIDAssistantUnchanged(t *testing.T) {
	req := &ir.Request{
		Model:     "gpt-5",
		MaxTokens: 64,
		Messages: []ir.Message{{
			Role:    ir.RoleAssistant,
			Content: []ir.Block{{Type: ir.BlockText, Text: "ok"}},
		}},
	}
	items := r213EncodeInput(t, req)
	for _, it := range items {
		if it["role"] == "assistant" {
			if _, has := it["status"]; has {
				t.Errorf("no-id assistant must not invent status: %v", it)
			}
			if _, has := it["id"]; has {
				t.Errorf("no-id assistant must not invent id: %v", it)
			}
		}
	}
}
