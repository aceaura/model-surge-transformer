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

func r89EncodeAnthropic(t *testing.T, msgs []ir.Message) (map[string]any, []string, *ir.Request) {
	t.Helper()
	out, ok := codec.Outbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("no anthropic outbound")
	}
	req := &ir.Request{Model: "claude-sonnet-4-6", MaxTokens: 128, Messages: msgs}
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

func r89Contents(m map[string]any) []any {
	msgs := m["messages"].([]any)
	out := make([]any, len(msgs))
	for i, msg := range msgs {
		out[i] = msg.(map[string]any)["content"]
	}
	return out
}

func TestR89AnthropicInteriorWhitespaceTextBlocksRemoved(t *testing.T) {
	msgs := []ir.Message{
		{Role: ir.RoleUser, Content: []ir.Block{
			{Type: ir.BlockText, Text: "hello"},
			{Type: ir.BlockText, Text: "  \n\t "},
			{Type: ir.BlockText, Text: ""},
		}},
	}
	m, notes, req := r89EncodeAnthropic(t, msgs)
	contents := r89Contents(m)
	c0 := contents[0].([]any)
	if len(c0) != 1 || c0[0].(map[string]any)["text"] != "hello" {
		t.Fatalf("whitespace-only text blocks must be removed: %v", c0)
	}
	if !strings.Contains(strings.Join(notes, "\n"), "dropped text blocks") {
		t.Errorf("expected dropped text blocks note, got %v", notes)
	}
	if len(req.Messages[0].Content) != 3 {
		t.Errorf("caller IR mutated: %+v", req.Messages[0].Content)
	}
}

func TestR89AnthropicAllWhitespaceMessageGetsNonEmptyFallback(t *testing.T) {
	msgs := []ir.Message{
		{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: " \n "}}},
	}
	m, _, _ := r89EncodeAnthropic(t, msgs)
	c0 := r89Contents(m)[0].([]any)
	if len(c0) != 1 || c0[0].(map[string]any)["text"] != codec.ConversationPlaceholder {
		t.Fatalf("all-whitespace message must fall back to non-empty placeholder: %v", c0)
	}
}

func TestR89AnthropicDocumentOnlyMessageGetsTextCompanion(t *testing.T) {
	pdf := ir.Block{Type: ir.BlockDocument, Media: &ir.Media{MediaType: "application/pdf", Data: "JVBERi0=", Name: "a.pdf"}}
	msgs := []ir.Message{
		{Role: ir.RoleUser, Content: []ir.Block{pdf}},
	}
	m, notes, _ := r89EncodeAnthropic(t, msgs)
	c0 := r89Contents(m)[0].([]any)
	if len(c0) != 2 {
		t.Fatalf("expected text placeholder + document, got %v", c0)
	}
	if c0[0].(map[string]any)["type"] != "text" || c0[0].(map[string]any)["text"] != codec.AnthropicDocumentCompanionText {
		t.Fatalf("first block should be text placeholder: %v", c0[0])
	}
	if c0[1].(map[string]any)["type"] != "document" {
		t.Fatalf("second block should be document: %v", c0[1])
	}
	if len(notes) != 0 {
		t.Errorf("companion placeholder is structural hygiene, must not add lossy notes: %v", notes)
	}
}

func TestR89AnthropicDocumentCompanionPlacedAfterThinking(t *testing.T) {
	pdf := ir.Block{Type: ir.BlockDocument, Media: &ir.Media{MediaType: "application/pdf", Data: "JVBERi0="}}
	msgs := []ir.Message{
		{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "see doc"}}},
		{Role: ir.RoleAssistant, Content: []ir.Block{
			{Type: ir.BlockThinking, Thinking: &ir.Thinking{Text: "reading", Signature: "sig1", SignatureFrom: codec.ProtocolAnthropic}},
			{Type: ir.BlockText, Text: "\n"}, // 纯空白文本块先被清掉，再补 document 伴随文本
			pdf,
		}},
	}
	m, _, _ := r89EncodeAnthropic(t, msgs)
	assistantContent := r89Contents(m)[1].([]any)
	if len(assistantContent) != 3 {
		t.Fatalf("expected [thinking, text, document], got %v", assistantContent)
	}
	if assistantContent[0].(map[string]any)["type"] != "thinking" ||
		assistantContent[1].(map[string]any)["text"] != codec.AnthropicDocumentCompanionText ||
		assistantContent[2].(map[string]any)["type"] != "document" {
		t.Fatalf("placeholder must sit after leading thinking blocks: %v", assistantContent)
	}
}

func TestR89AnthropicDocumentWithUsableTextUnchanged(t *testing.T) {
	pdf := ir.Block{Type: ir.BlockDocument, Media: &ir.Media{MediaType: "application/pdf", Data: "JVBERi0="}}
	msgs := []ir.Message{
		{Role: ir.RoleUser, Content: []ir.Block{pdf, {Type: ir.BlockText, Text: "summarize this"}}},
	}
	m, notes, _ := r89EncodeAnthropic(t, msgs)
	c0 := r89Contents(m)[0].([]any)
	if len(c0) != 2 || c0[1].(map[string]any)["text"] != "summarize this" {
		t.Fatalf("message already has text, should not add placeholder: %v", c0)
	}
	if strings.Contains(strings.Join(notes, "\n"), "alongside document") {
		t.Errorf("unexpected note when text already present: %v", notes)
	}
}
