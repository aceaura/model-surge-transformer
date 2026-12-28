// Placement: backend/codec/r317tb_system_breakpoint_test.go
// Package: codec_test (external test package; imports codec + all four protocol
// packages for registration, same pattern as r260_w3_b_test.go)
//
// Lane B (W21): system 提示上的 prompt_cache_breakpoint 投给 responses 时被静默
// 丢弃。responses 把 req.System 折成 instructions 纯字符串（encode_request.go 的
// joinText(req.System)），没有逐块断点槽位；而 describeBlocksLossy 此前对 responses
// 一律豁免断点注记（只考虑到消息正文部件仍逐块携带断点，见 r260 锁定），导致系统块
// 上的断点蒸发却无任何注记——与 anthropic/gemini 都报「dropped prompt_cache_breakpoint」
// 的纪律不对称。修复后：responses 仅在 system 上下文报断点丢弃，消息正文/工具结果
// 仍逐块保留断点而不报（r260 不变）；chat 的 system 走 encodeContent 逐块保留断点，
// 依旧不报。以下钉住该判据及控制组。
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

func r317tbDecode(t *testing.T, proto, body string) *ir.Request {
	t.Helper()
	ic, ok := codec.Inbound(proto)
	if !ok {
		t.Fatalf("inbound %q missing", proto)
	}
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("%s DecodeRequest: %v", proto, err)
	}
	return req
}

func r317tbNotes(t *testing.T, req *ir.Request, target string) string {
	t.Helper()
	oc, ok := codec.Outbound(target)
	if !ok {
		t.Fatalf("outbound %q missing", target)
	}
	return strings.Join(codec.DescribeLossy(req, target, oc.Caps()), "; ")
}

func r317tbEncodeBody(t *testing.T, req *ir.Request, target string) []byte {
	t.Helper()
	oc, ok := codec.Outbound(target)
	if !ok {
		t.Fatalf("outbound %q missing", target)
	}
	body, err := oc.EncodeRequest(req.Clone())
	if err != nil {
		t.Fatalf("%s EncodeRequest: %v", target, err)
	}
	return body
}

// r317tbSysReq 构造一个带断点的-leading system 请求（chat 入站把会话前的
// system 消息上提为 req.System，部件断点随之进 System 块）。
func r317tbSysReq(t *testing.T) *ir.Request {
	t.Helper()
	return r317tbDecode(t, "chat_completions", `{"model":"gpt-5.6","max_tokens":128,"messages":[`+
		`{"role":"system","content":[{"type":"text","text":"sys-a","prompt_cache_breakpoint":{"mode":"explicit"}}]},`+
		`{"role":"user","content":"hi"}]}`)
}

// 核心：system 块带断点投给 responses，instructions 字符串无断点槽位→须报丢弃注记，
// 且出站 body 不泄露 prompt_cache_breakpoint 键。修复前 responses 豁免注记→此测试 FAIL。
func TestR317TBSystemBreakpointResponsesNoted(t *testing.T) {
	req := r317tbSysReq(t)
	if len(req.System) == 0 || req.System[0].PromptCacheBreakpoint == "" {
		t.Fatalf("前置：system 块应携带断点: %+v", req.System)
	}
	notes := r317tbNotes(t, req, "responses")
	if !strings.Contains(notes, "prompt_cache_breakpoint") || !strings.Contains(notes, "dropped") {
		t.Errorf("responses 应报 dropped prompt_cache_breakpoint（system→instructions 无断点槽位），got: %q", notes)
	}
	if strings.Contains(string(r317tbEncodeBody(t, req, "responses")), "prompt_cache_breakpoint") {
		t.Errorf("responses 出站不应泄露 prompt_cache_breakpoint 键")
	}
}

// 控制组：chat 的 system 走 encodeContent 逐块保留断点→不报注记，且出站保留断点键。
func TestR317TBSystemBreakpointChatPreserved(t *testing.T) {
	req := r317tbSysReq(t)
	if notes := r317tbNotes(t, req, "chat_completions"); strings.Contains(notes, "prompt_cache_breakpoint") {
		t.Errorf("chat system 逐块保留断点，不应报注记: %q", notes)
	}
	var m map[string]any
	if err := json.Unmarshal(r317tbEncodeBody(t, req, "chat_completions"), &m); err != nil {
		t.Fatalf("unmarshal chat body: %v", err)
	}
	msgs := m["messages"].([]any)
	parts, ok := msgs[0].(map[string]any)["content"].([]any)
	if !ok || len(parts) == 0 {
		t.Fatalf("chat system content 应为部件数组（断点保留）: %+v", msgs[0])
	}
	if _, ok := parts[0].(map[string]any)["prompt_cache_breakpoint"]; !ok {
		t.Errorf("chat system 部件应保留 prompt_cache_breakpoint: %+v", parts[0])
	}
}

// 控制组：anthropic/gemini 无断点字段，system 断点照旧报丢弃（修复前后均成立）。
func TestR317TBSystemBreakpointAnthropicGeminiNoted(t *testing.T) {
	req := r317tbSysReq(t)
	for _, target := range []string{"anthropic", "gemini"} {
		notes := r317tbNotes(t, req, target)
		if !strings.Contains(notes, "prompt_cache_breakpoint") || !strings.Contains(notes, "dropped") {
			t.Errorf("%s 应报 dropped prompt_cache_breakpoint, got: %q", target, notes)
		}
	}
}

// 控制组（r260 锁定）：消息正文部件断点投给 responses 仍逐块保留→不报注记。
// 修复只针对 system 上下文，不得波及消息正文。
func TestR317TBMessageBreakpointResponsesStillSilent(t *testing.T) {
	req := r317tbDecode(t, "chat_completions", `{"model":"gpt-5.6","max_tokens":128,"messages":[`+
		`{"role":"user","content":[{"type":"text","text":"a","prompt_cache_breakpoint":{"mode":"explicit"}}]}]}`)
	if notes := r317tbNotes(t, req, "responses"); strings.Contains(notes, "prompt_cache_breakpoint") {
		t.Errorf("responses 消息正文部件保留断点，不应报注记: %q", notes)
	}
}

// 控制组：system 无断点时任何协议都不报断点注记。
func TestR317TBSystemNoBreakpointStaysClean(t *testing.T) {
	req := r317tbDecode(t, "chat_completions", `{"model":"gpt-5.6","max_tokens":128,"messages":[`+
		`{"role":"system","content":"plain system"},{"role":"user","content":"hi"}]}`)
	for _, target := range []string{"anthropic", "chat_completions", "responses", "gemini"} {
		if notes := r317tbNotes(t, req, target); strings.Contains(notes, "prompt_cache_breakpoint") {
			t.Errorf("%s: system 无断点时不应有断点注记: %q", target, notes)
		}
	}
}
