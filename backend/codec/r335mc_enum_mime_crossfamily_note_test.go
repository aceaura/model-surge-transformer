package codec_test

// Placement: backend/codec/r335mc_enum_mime_crossfamily_note_test.go
//
// W27 Lane C：gemini 的 responseMimeType=text/x.enum 是枚举输出专属修饰
// （模型直出未加引号的枚举词元）。IR 以 ResponseFormat.MIMEType 记录、仅
// gemini 同族出站回写；跨族到 chat/responses/anthropic 时结构化输出槽位
// 没有 MIME 维度，输出变成 JSON 编码（如带引号的 JSON 字符串）——此前
// 这一维静默丢弃，没有任何有损注记，客户端按原 MIME 解析会拿到形状不符
// 的载荷却无从归因。与 description/strict/name 的跨族丢维注记同类补齐。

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

// r335mcHasNote 报告注记列表里是否有含 substr 的一条。
func r335mcHasNote(notes []string, substr string) bool {
	for _, n := range notes {
		if strings.Contains(n, substr) {
			return true
		}
	}
	return false
}

// r335mcDecodeGemini 解一份 gemini 入站请求。
func r335mcDecodeGemini(t *testing.T, body string) *ir.Request {
	t.Helper()
	ic, ok := codec.Inbound("gemini")
	if !ok {
		t.Fatal("gemini inbound not registered")
	}
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("gemini DecodeRequest: %v", err)
	}
	return req
}

// r335mcLossy 走目标协议的有损编码，返回请求体与注记。
func r335mcLossy(t *testing.T, out string, req *ir.Request) ([]byte, []string) {
	t.Helper()
	oc, ok := codec.Outbound(out)
	if !ok {
		t.Fatalf("outbound %q not registered", out)
	}
	le, ok := oc.(codec.LossyEncoder)
	if !ok {
		t.Fatalf("outbound %q must implement LossyEncoder", out)
	}
	body, notes, err := le.EncodeRequestLossy(req.Clone())
	if err != nil {
		t.Fatalf("%s EncodeRequestLossy: %v", out, err)
	}
	return body, notes
}

const r335mcEnumSchemaReq = `{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"text":"Classify sentiment"}]}],"generationConfig":{"responseMimeType":"text/x.enum","responseSchema":{"type":"STRING","enum":["POSITIVE","NEGATIVE"]}}}`

const r335mcEnumMimeOnlyReq = `{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"text":"Pick one"}]}],"generationConfig":{"responseMimeType":"text/x.enum"}}`

// TestR335MCEnumMimeCrossFamilyNote 是核心回归：text/x.enum 跨族到三个
// 非 gemini 目标时，MIME 修饰丢维必须报出有损注记。修复前完全静默。
func TestR335MCEnumMimeCrossFamilyNote(t *testing.T) {
	targets := []struct{ name, model string }{
		{"chat_completions", "gpt-4o"},
		{"responses", "gpt-4o"},
		{"anthropic", "claude-sonnet-4-5"},
	}
	for _, body := range []string{r335mcEnumSchemaReq, r335mcEnumMimeOnlyReq} {
		req := r335mcDecodeGemini(t, body)
		if req.ResponseFormat == nil || req.ResponseFormat.MIMEType != "text/x.enum" {
			t.Fatalf("inbound did not record text/x.enum mime: %+v", req.ResponseFormat)
		}
		for _, tg := range targets {
			t.Run(tg.name, func(t *testing.T) {
				r := req.Clone()
				r.Model = tg.model
				_, notes := r335mcLossy(t, tg.name, r)
				if !r335mcHasNote(notes, "response_format.mime_type") || !r335mcHasNote(notes, "text/x.enum") {
					t.Errorf("%s: cross-family text/x.enum drop is silent, notes=%v", tg.name, notes)
				}
			})
		}
	}
}

// TestR335MCEnumMimeSameFamilySilent 是对照组：gemini 同族往返 MIME 原样
// 回写，不得报 mime_type 丢维注记（修复前后都 PASS）。
func TestR335MCEnumMimeSameFamilySilent(t *testing.T) {
	req := r335mcDecodeGemini(t, r335mcEnumSchemaReq)
	body, notes := r335mcLossy(t, "gemini", req)
	if r335mcHasNote(notes, "response_format.mime_type") {
		t.Errorf("same-family gemini must not report mime drop: %v", notes)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("bad gemini body: %v", err)
	}
	var gc map[string]json.RawMessage
	if err := json.Unmarshal(m["generationConfig"], &gc); err != nil {
		t.Fatalf("missing generationConfig: %v", err)
	}
	var mime string
	_ = json.Unmarshal(gc["responseMimeType"], &mime)
	if mime != "text/x.enum" {
		t.Errorf("same-family responseMimeType = %q, want text/x.enum", mime)
	}
}

// TestR335MCPlainJSONMimeNoNote 是对照组：普通 application/json 不记
// MIMEType（默认形态），跨族不得凭空报 mime_type 注记（修复前后都 PASS）。
func TestR335MCPlainJSONMimeNoNote(t *testing.T) {
	req := r335mcDecodeGemini(t, `{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"text":"JSON please"}]}],"generationConfig":{"responseMimeType":"application/json"}}`)
	if req.ResponseFormat == nil || req.ResponseFormat.MIMEType != "" {
		t.Fatalf("plain application/json must not record a mime modifier: %+v", req.ResponseFormat)
	}
	for _, name := range []string{"chat_completions", "responses", "anthropic"} {
		r := req.Clone()
		r.Model = "gpt-4o"
		if name == "anthropic" {
			r.Model = "claude-sonnet-4-5"
		}
		_, notes := r335mcLossy(t, name, r)
		if r335mcHasNote(notes, "response_format.mime_type") {
			t.Errorf("%s: plain JSON mime invented a drop note: %v", name, notes)
		}
	}
}

// TestR335MCEnumMimeConstraintStillCarried 是对照组：注记补齐不得改变
// 请求字节——跨族 schema 约束（enum 值集）仍原样送达，丢的只是 MIME 形态。
func TestR335MCEnumMimeConstraintStillCarried(t *testing.T) {
	req := r335mcDecodeGemini(t, r335mcEnumSchemaReq)
	r := req.Clone()
	r.Model = "gpt-4o"
	body, notes := r335mcLossy(t, "chat_completions", r)
	if !r335mcHasNote(notes, "response_format.mime_type") {
		t.Errorf("missing mime drop note: %v", notes)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("bad chat body: %v", err)
	}
	var rf map[string]json.RawMessage
	if err := json.Unmarshal(m["response_format"], &rf); err != nil {
		t.Fatalf("missing response_format: %v", err)
	}
	var typ string
	_ = json.Unmarshal(rf["type"], &typ)
	if typ != "json_schema" {
		t.Errorf("response_format.type = %q, want json_schema (constraint preserved)", typ)
	}
	if !strings.Contains(string(rf["json_schema"]), "POSITIVE") {
		t.Errorf("enum values lost in cross-family schema: %s", rf["json_schema"])
	}
}
