// Placement: backend/codec/r539d4c_resumption_test.go
// Package clause: package codec_test
//
// Lane C：anthropic 2.25.0 beta 命名空间新增的回合续传配置 resumption
// （官方 beta message_create_params.resumption，BetaResumptionParam：
// {"type":"enabled"} 开启续传 / {"type":"enabled","token":...} 携带上一响应
// stop_details.resumption 的续传令牌继续该回合 / {"type":"disabled"} 显式默认）
// 被入站解码静默丢弃，零注记。开启后上游在 max_tokens/服务器超时/pause_turn/拒绝处
// 把未完成块留在 content 之外、经 stop_details.resumption 给出续传令牌；官方
// BetaAutoResumeMiddleware 更在每次 beta.messages.create 上自动注入
// body["resumption"]={"type":"enabled"}（lib/middleware/_auto_resume.py:140,146-147）。
// ir.Request 无 resumption 槽位，wireRequest 不建模该键，json.Unmarshal 静默吞掉，
// 连同族 anthropic→anthropic 往返也丢，且无任何 DecodeNotes 说明。修复为请求侧注记
// （与 ToolResultStatusDropNote 同款 DecodeNotes 通道）：真实载荷（type==enabled，
// 含/不含 token）报出，disabled/空壳/缺省/null 静默（规则 a）。
//
// 运行包：go test ./codec -run TestR539D4C -count=1 -v
// 修复前：TestR539D4CResumption{Enabled,Token}Noted 核心断言因运行时缺注记 FAIL；
// 对照组（disabled/缺省/null/空壳静默、thinking 保真、线形体不变）PASS。修复后全 PASS。
package codec_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// d4cDecode 解码 anthropic 请求体，返回 IR 与请求侧注记。
func d4cDecode(t *testing.T, body string) (*ir.Request, []string) {
	t.Helper()
	ic, ok := codec.Inbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("anthropic inbound missing")
	}
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	return req, req.DecodeNotes
}

// d4cResumptionNote 找出回合续传配置丢损注记。
func d4cResumptionNote(notes []string) string {
	for _, n := range notes {
		if strings.Contains(n, "turn-resumption configuration") &&
			strings.Contains(n, "resumption") {
			return n
		}
	}
	return ""
}

// TestR539D4CResumptionEnabledNoted 是核心失败断言：resumption {"type":"enabled"}
// （开启回合续传）时须报一条续传配置丢损注记。修复前零注记 FAIL。
func TestR539D4CResumptionEnabledNoted(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"resumption":{"type":"enabled"},` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := d4cDecode(t, body)
	if d4cResumptionNote(notes) == "" {
		t.Fatalf("resumption enabled 却无续传配置丢损注记；notes=%v", notes)
	}
}

// TestR539D4CResumptionTokenNoted 是核心失败断言：resumption 携带续传令牌
// {"type":"enabled","token":...}（继续上一回合）也须报注记。修复前 FAIL。
func TestR539D4CResumptionTokenNoted(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"resumption":{"type":"enabled","token":"rsm_abc123XYZ"},` +
		`"messages":[{"role":"user","content":"continue"}]}`
	_, notes := d4cDecode(t, body)
	if d4cResumptionNote(notes) == "" {
		t.Fatalf("resumption enabled+token 却无续传配置注记；notes=%v", notes)
	}
}

// TestR539D4CResumptionDisabledSilent 是对照组：{"type":"disabled"} 是显式默认、
// 与缺省语义等价（官方「the default, returns no token」），不得报注记（规则 a）。
// 修复前后均 PASS。
func TestR539D4CResumptionDisabledSilent(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"resumption":{"type":"disabled"},` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := d4cDecode(t, body)
	if n := d4cResumptionNote(notes); n != "" {
		t.Fatalf("resumption disabled（默认等价）误报续传注记：%q", n)
	}
}

// TestR539D4CResumptionAbsentSilent 是对照组：缺省 resumption 不得报注记。
// 修复前后均 PASS。
func TestR539D4CResumptionAbsentSilent(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"messages":[{"role":"user","content":"hi"}]}`
	_, notes := d4cDecode(t, body)
	if n := d4cResumptionNote(notes); n != "" {
		t.Fatalf("缺省 resumption 误报续传注记：%q", n)
	}
}

// TestR539D4CResumptionNullSilent 是对照组：显式 null 与缺省同义，不得报注记。
// 修复前后均 PASS。
func TestR539D4CResumptionNullSilent(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"resumption":null,` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := d4cDecode(t, body)
	if n := d4cResumptionNote(notes); n != "" {
		t.Fatalf("resumption null 误报续传注记：%q", n)
	}
}

// TestR539D4CResumptionEmptyShellSilent 是对照组：空对象壳 {} 不承载续传声明，
// 不得报注记（规则 a）。修复前后均 PASS。
func TestR539D4CResumptionEmptyShellSilent(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"resumption":{},` +
		`"messages":[{"role":"user","content":"hi"}]}`
	_, notes := d4cDecode(t, body)
	if n := d4cResumptionNote(notes); n != "" {
		t.Fatalf("resumption 空壳误报续传注记：%q", n)
	}
}

// TestR539D4CResumptionMalformedSilent 是对照组：非对象/未知 type 的畸形值只是
// 不计入载荷，请求照常解码、不新增拒绝路径、不误报注记。修复前后均 PASS。
func TestR539D4CResumptionMalformedSilent(t *testing.T) {
	for _, res := range []string{`"resumption":"enabled",`, `"resumption":{"type":"bogus"},`, `"resumption":42,`} {
		body := `{"model":"claude-sonnet-4-5","max_tokens":2048,` + res +
			`"messages":[{"role":"user","content":"hi"}]}`
		_, notes := d4cDecode(t, body)
		if n := d4cResumptionNote(notes); n != "" {
			t.Fatalf("畸形 resumption 误报续传注记：%q", n)
		}
	}
}

// TestR539D4CResumptionThinkingPreserved 是对照组：resumption enabled 与 thinking
// 并存时，既有 thinking 解码路径不被本次修复扰动（adaptive 保真），且续传注记照报。
// 修复前后 thinking 均保真；注记断言修复前 FAIL、修复后 PASS（核心兼具对照）。
func TestR539D4CResumptionThinkingPreserved(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"resumption":{"type":"enabled"},` +
		`"thinking":{"type":"adaptive"},"messages":[{"role":"user","content":"hi"}]}`
	req, notes := d4cDecode(t, body)
	if req.Thinking == nil || req.Thinking.Adaptive != true {
		t.Fatalf("thinking adaptive 未保真：%+v", req.Thinking)
	}
	if d4cResumptionNote(notes) == "" {
		t.Fatalf("resumption enabled（与 thinking 并存）却无续传注记；notes=%v", notes)
	}
}

// TestR539D4CResumptionWireUnchanged 是对照组：note-only 修复不改线形体——
// 带 resumption enabled 的请求同族再编码后，线形体不含 resumption 键（不被凭空
// 写出），model/messages 保真。修复前后均 PASS（resumption 本就无槽位）。
func TestR539D4CResumptionWireUnchanged(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":2048,"resumption":{"type":"enabled"},` +
		`"messages":[{"role":"user","content":"hi"}]}`
	req, _ := d4cDecode(t, body)
	oc, ok := codec.Outbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("anthropic outbound missing")
	}
	le, ok := oc.(codec.LossyEncoder)
	if !ok {
		t.Fatal("anthropic outbound not lossy")
	}
	enc, _, err := le.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy: %v", err)
	}
	if strings.Contains(string(enc), `"resumption"`) {
		t.Fatalf("note-only 修复不应把 resumption 写回线形体：%s", enc)
	}
	if !strings.Contains(string(enc), `"model":"claude-sonnet-4-5"`) {
		t.Fatalf("model 未保真：%s", enc)
	}
}
