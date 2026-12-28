// Placement: backend/codec/r332na_chat_system_media_test.go
// package: codec_test
// W26 Lane A regression: Chat Completions system content parts must be text-only
// (official OpenAI SDK ChatCompletionSystemMessageParam). Cross-family system
// media (e.g. Gemini systemInstruction inlineData image) must be downgraded to
// descriptive text, not emitted as an image_url part that upstream rejects.
package codec_test

import (
	"encoding/base64"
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

// r332naPNG 是一段最小合法 PNG 头 base64（仅用于形状保真，非真实图像）。
func r332naPNG() string {
	return base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\n fake-image-bytes"))
}

// r332naGeminiSystemImageReq 组装官方形状的 Gemini generateContent 请求：
// systemInstruction 带一个文本 part 与一个 inlineData 图片 part。
func r332naGeminiSystemImageReq() []byte {
	req := map[string]any{
		"model": "gemini-2.5-pro",
		"systemInstruction": map[string]any{
			"role": "system",
			"parts": []map[string]any{
				{"text": "be terse"},
				{"inlineData": map[string]any{
					"mimeType":    "image/png",
					"data":        r332naPNG(),
					"displayName": "ref.png",
				}},
			},
		},
		"contents": []map[string]any{
			{"role": "user", "parts": []map[string]any{{"text": "hi"}}},
		},
	}
	b, err := json.Marshal(req)
	if err != nil {
		panic(err)
	}
	return b
}

func r332naDecodeGemini(t *testing.T, body []byte) *ir.Request {
	t.Helper()
	ic, ok := codec.Inbound(codec.ProtocolGemini)
	if !ok {
		t.Fatal("gemini inbound missing")
	}
	req, err := ic.DecodeRequest(body)
	if err != nil {
		t.Fatalf("gemini DecodeRequest: %v", err)
	}
	return req
}

func r332naEncode(t *testing.T, name string, req *ir.Request) ([]byte, []string) {
	t.Helper()
	oc, ok := codec.Outbound(name)
	if !ok {
		t.Fatalf("%s outbound missing", name)
	}
	le := oc.(codec.LossyEncoder)
	body, notes, err := le.EncodeRequestLossy(req.Clone())
	if err != nil {
		t.Fatalf("%s EncodeRequestLossy: %v", name, err)
	}
	return body, notes
}

// r332naChatSystemParts 解出 chat 请求首条 system 消息的 content：
// 返回 (是否裸字符串, 各 part 的 type 列表, 原文)。
func r332naChatSystemParts(t *testing.T, body []byte) (bool, []string, string) {
	t.Helper()
	var w struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &w); err != nil {
		t.Fatalf("chat body not json: %v\n%s", err, body)
	}
	if len(w.Messages) == 0 || w.Messages[0].Role != "system" {
		t.Fatalf("expected leading system message, got %+v", w.Messages)
	}
	raw := string(w.Messages[0].Content)
	var s string
	if err := json.Unmarshal(w.Messages[0].Content, &s); err == nil {
		return true, nil, raw
	}
	var parts []struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(w.Messages[0].Content, &parts); err != nil {
		t.Fatalf("system content neither string nor part array: %v\n%s", err, raw)
	}
	types := make([]string, 0, len(parts))
	for _, p := range parts {
		types = append(types, p.Type)
	}
	return false, types, raw
}

func r332naHasNote(notes []string, sub string) bool {
	for _, n := range notes {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

// TestR332NAChatSystemMediaTextOnly 是核心失败断言：OpenAI 的 system 消息
// content parts 只认 text（官方 SDK ChatCompletionSystemMessageParam）。Gemini
// systemInstruction 的图片跨族到 Chat Completions 时若照编成 image_url part，
// 上游按非法 content type 拒整轮。修复前 system content 含 image_url part（FAIL）；
// 修复后媒体降级成说明性文本，content 为纯文本（PASS），且图片以文字描述保留。
func TestR332NAChatSystemMediaTextOnly(t *testing.T) {
	req := r332naDecodeGemini(t, r332naGeminiSystemImageReq())
	body, notes := r332naEncode(t, codec.ProtocolChatCompletions, req)
	isStr, types, raw := r332naChatSystemParts(t, body)
	if !isStr {
		for _, ty := range types {
			if ty != "text" {
				t.Fatalf("chat system content carries non-text part %q (OpenAI system parts are text-only): %s", ty, raw)
			}
		}
	}
	// 图片不能静默蒸发：降级文本里须保留文件名作文字描述。
	if !strings.Contains(raw, "ref.png") {
		t.Errorf("system image silently dropped (no textual description): %s", raw)
	}
	if !strings.Contains(raw, "be terse") {
		t.Errorf("system text lost: %s", raw)
	}
	if !r332naHasNote(notes, "system media") {
		t.Errorf("expected a system media downgrade note, got %v", notes)
	}
}

// TestR332NAAnthropicSystemImageNative 是对照：Anthropic 的 system 原生收图，
// Gemini 系统图片跨族到 Anthropic 仍为原生 image 块（修复前后均 PASS）。
func TestR332NAAnthropicSystemImageNative(t *testing.T) {
	req := r332naDecodeGemini(t, r332naGeminiSystemImageReq())
	body, _ := r332naEncode(t, codec.ProtocolAnthropic, req)
	var obj struct {
		System []struct {
			Type string `json:"type"`
		} `json:"system"`
	}
	if err := json.Unmarshal(body, &obj); err != nil {
		t.Fatalf("anthropic body not json: %v\n%s", err, body)
	}
	found := false
	for _, b := range obj.System {
		if b.Type == "image" {
			found = true
		}
	}
	if !found {
		t.Errorf("anthropic system should carry native image block: %s", body)
	}
}

// TestR332NAResponsesSystemImageDowngraded 是对照：responses 的 instructions
// 是纯字符串，系统图片本就降级成文字（修复前后均 PASS）。
func TestR332NAResponsesSystemImageDowngraded(t *testing.T) {
	req := r332naDecodeGemini(t, r332naGeminiSystemImageReq())
	body, notes := r332naEncode(t, codec.ProtocolResponses, req)
	var obj struct {
		Instructions string `json:"instructions"`
	}
	if err := json.Unmarshal(body, &obj); err != nil {
		t.Fatalf("responses body not json: %v\n%s", err, body)
	}
	if !strings.Contains(obj.Instructions, "ref.png") {
		t.Errorf("responses instructions should describe the system image: %q", obj.Instructions)
	}
	if !r332naHasNote(notes, "system media") {
		t.Errorf("expected system media note for responses, got %v", notes)
	}
}

// TestR332NAChatPureTextSystemMerge 是对照：多段纯文本系统提示仍以空行合并、
// 不引入任何注记（修复前后均 PASS，确保媒体降级不波及纯文本路径）。
func TestR332NAChatPureTextSystemMerge(t *testing.T) {
	ic, _ := codec.Inbound(codec.ProtocolAnthropic)
	req, err := ic.DecodeRequest([]byte(`{"model":"claude-sonnet-4-6","max_tokens":64,` +
		`"system":[{"type":"text","text":"You are a helpful assistant."},` +
		`{"type":"text","text":"Always reply in French."}],` +
		`"messages":[{"role":"user","content":"Bonjour"}]}`))
	if err != nil {
		t.Fatalf("anthropic DecodeRequest: %v", err)
	}
	body, notes := r332naEncode(t, codec.ProtocolChatCompletions, req)
	isStr, _, raw := r332naChatSystemParts(t, body)
	if !isStr {
		t.Fatalf("pure-text multi-block system should fold to a string: %s", raw)
	}
	if !strings.Contains(raw, "You are a helpful assistant.\\n\\nAlways reply in French.") {
		t.Errorf("system blocks not joined with blank line: %s", raw)
	}
	if len(notes) != 0 {
		t.Errorf("pure-text system must not produce notes: %v", notes)
	}
}

// TestR332NAChatSingleTextSystem 是对照：单块文本系统提示原样为干净字符串，
// 不追加多余换行（修复前后均 PASS）。
func TestR332NAChatSingleTextSystem(t *testing.T) {
	ic, _ := codec.Inbound(codec.ProtocolAnthropic)
	req, err := ic.DecodeRequest([]byte(`{"model":"claude-sonnet-4-6","max_tokens":64,` +
		`"system":[{"type":"text","text":"Solo rule."}],` +
		`"messages":[{"role":"user","content":"Hi"}]}`))
	if err != nil {
		t.Fatalf("anthropic DecodeRequest: %v", err)
	}
	body, notes := r332naEncode(t, codec.ProtocolChatCompletions, req)
	isStr, _, raw := r332naChatSystemParts(t, body)
	if !isStr || raw != `"Solo rule."` {
		t.Errorf("single text system should be clean string \"Solo rule.\": %s", raw)
	}
	if len(notes) != 0 {
		t.Errorf("single text system must not produce notes: %v", notes)
	}
}
