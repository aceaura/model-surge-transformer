package codec_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r281vbDecodeAnthropicReq(t *testing.T, raw string) *ir.Request {
	t.Helper()
	ic, ok := codec.Inbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("anthropic inbound missing")
	}
	req, err := ic.DecodeRequest([]byte(raw))
	if err != nil {
		t.Fatalf("anthropic DecodeRequest: %v", err)
	}
	return req
}

func r281vbChatSystemContent(t *testing.T, body []byte) json.RawMessage {
	t.Helper()
	var w struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &w); err != nil {
		t.Fatalf("chat body not json: %v", err)
	}
	if len(w.Messages) == 0 || w.Messages[0].Role != "system" {
		t.Fatalf("expected leading system message, got %+v", w.Messages)
	}
	return w.Messages[0].Content
}

// Anthropic system 数组的多段独立文本块跨族到 Chat Completions 时不能被无分隔粘成一句。
func TestR281VBChatSystemBlocksKeepSeparator(t *testing.T) {
	req := r281vbDecodeAnthropicReq(t, `{"model":"claude-sonnet-4-6","max_tokens":64,`+
		`"system":[{"type":"text","text":"You are a helpful assistant."},`+
		`{"type":"text","text":"Always reply in French."}],`+
		`"messages":[{"role":"user","content":"Bonjour"}]}`)
	oc, _ := codec.Outbound(codec.ProtocolChatCompletions)
	le := oc.(codec.LossyEncoder)
	body, _, err := le.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy: %v", err)
	}
	var content string
	if err := json.Unmarshal(r281vbChatSystemContent(t, body), &content); err != nil {
		t.Fatalf("expected string system content for pure text blocks: %v", err)
	}
	want := "You are a helpful assistant.\n\nAlways reply in French."
	if content != want {
		t.Errorf("system blocks fused without separator: got %q, want %q", content, want)
	}
	plain, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("EncodeRequest: %v", err)
	}
	if !bytes.Equal(plain, body) {
		t.Errorf("EncodeRequest != EncodeRequestLossy on multi-block system")
	}
}

// 正向对照：单块仍是干净字符串（不追加多余换行）；带显式缓存断点的多块保持 parts
// 数组且各块独立；同族 Anthropic 多文本块原样保留为块数组。
func TestR281VBSystemBoundaryControls(t *testing.T) {
	single := r281vbDecodeAnthropicReq(t, `{"model":"claude-sonnet-4-6","max_tokens":64,`+
		`"system":[{"type":"text","text":"Solo rule."}],"messages":[{"role":"user","content":"Hi"}]}`)
	ocChat, _ := codec.Outbound(codec.ProtocolChatCompletions)
	b1, err := ocChat.EncodeRequest(single)
	if err != nil {
		t.Fatalf("EncodeRequest single: %v", err)
	}
	var s string
	if err := json.Unmarshal(r281vbChatSystemContent(t, b1), &s); err != nil || s != "Solo rule." {
		t.Errorf("single system block content = %q (err=%v), want %q", s, err, "Solo rule.")
	}

	bp := &ir.Request{
		Model:     "gpt-4o",
		MaxTokens: 16,
		System: []ir.Block{
			{Type: ir.BlockText, Text: "Alpha rule"},
			{Type: ir.BlockText, Text: "Beta rule", PromptCacheBreakpoint: `{"mode":"explicit"}`},
		},
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "Go"}}}},
	}
	b2, err := ocChat.EncodeRequest(bp)
	if err != nil {
		t.Fatalf("EncodeRequest breakpoint: %v", err)
	}
	var parts []map[string]any
	if err := json.Unmarshal(r281vbChatSystemContent(t, b2), &parts); err != nil || len(parts) != 2 {
		t.Fatalf("breakpoint system should stay 2-part array, got %s (err=%v)", b2, err)
	}
	if parts[0]["text"] != "Alpha rule" || parts[1]["text"] != "Beta rule" {
		t.Errorf("breakpoint system part texts changed: %+v", parts)
	}

	multi := r281vbDecodeAnthropicReq(t, `{"model":"claude-sonnet-4-6","max_tokens":64,`+
		`"system":[{"type":"text","text":"First rule."},{"type":"text","text":"Second rule."}],`+
		`"messages":[{"role":"user","content":"Hi"}]}`)
	ocAnt, _ := codec.Outbound(codec.ProtocolAnthropic)
	b3, err := ocAnt.EncodeRequest(multi)
	if err != nil {
		t.Fatalf("EncodeRequest anthropic: %v", err)
	}
	var antBody struct {
		System json.RawMessage `json:"system"`
	}
	if err := json.Unmarshal(b3, &antBody); err != nil {
		t.Fatalf("anthropic body unmarshal: %v", err)
	}
	var sys []map[string]any
	if err := json.Unmarshal(antBody.System, &sys); err != nil || len(sys) != 2 {
		t.Fatalf("anthropic native system should keep 2 blocks, got %s (err=%v)", antBody.System, err)
	}
	if sys[0]["text"] != "First rule." || sys[1]["text"] != "Second rule." {
		t.Errorf("anthropic system blocks altered: %+v", sys)
	}
}
