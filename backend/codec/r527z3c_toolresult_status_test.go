// Placement: backend/codec/r527z3c_toolresult_status_test.go
// Package clause: package codec_test
//
// Lane C：anthropic 2.25.0 新增的 tool_result 块生命周期态 status
// （官方 tool_result_block_param.status，枚举 running|completed|failed）被入站
// 解码静默丢弃，零注记。running 保持工具调用开放以便后续 user 消息继续补结果，
// failed 等价 is_error:true（官方规定 status 与 is_error 不能同发）；completed
// 与「缺省 status 且 is_error=false」语义等价、不承载额外信息。ir.ToolResult 只有
// IsError 而无 status 槽位，decode_request.go 的 tool_result 分支只读
// ToolUseID/Content/IsError/ToolsetName，status 入站即蒸发，连同族
// anthropic→anthropic 往返也丢，且无任何 DecodeNotes 说明。修复为请求侧注记
// （与 ToolResultProvenanceDropNote 同款 DecodeNotes 通道）：真实载荷
// （running/failed）计数报出，completed/空壳/缺省静默（规则 a）。
//
// 运行包：go test ./codec -run TestR527Z3C -count=1 -v
// 修复前：TestR527Z3CToolResultStatus{Running,Failed}Noted / CountAggregated 等
// 核心断言因运行时缺注记 FAIL；对照组（completed/缺省/空壳静默、is_error 保真、
// 线形体不变）PASS。修复后全部 PASS。
package codec_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// z3cDecode 解码 anthropic 请求体，返回 IR 与请求侧注记。
func z3cDecode(t *testing.T, body string) (*ir.Request, []string) {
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

// z3cStatusNote 找出 tool_result 生命周期态丢损注记（含计数）。
func z3cStatusNote(notes []string) string {
	for _, n := range notes {
		if strings.Contains(n, "tool-call lifecycle status") &&
			strings.Contains(n, "tool result block") {
			return n
		}
	}
	return ""
}

// z3cToolResult 取出请求里第一个 tool_result 块。
func z3cToolResult(req *ir.Request) *ir.ToolResult {
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.ToolResult != nil {
				return b.ToolResult
			}
		}
	}
	return nil
}

// TestR527Z3CToolResultStatusRunningNoted 是核心失败断言：tool_result 带
// status:running（保持调用开放）时须报一条生命周期态丢损注记。修复前零注记 FAIL。
func TestR527Z3CToolResultStatusRunningNoted(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":256,"messages":[{"role":"user","content":[` +
		`{"type":"tool_result","tool_use_id":"toolu_01A","status":"running","content":"partial"}` +
		`]}]}`
	req, notes := z3cDecode(t, body)
	note := z3cStatusNote(notes)
	if note == "" {
		t.Fatalf("tool_result 携带 status:running 却无生命周期态丢损注记；notes=%v", notes)
	}
	if !strings.Contains(note, "1 tool result block") {
		t.Errorf("注记计数应为 1，got %q", note)
	}
	// 结果本体不受影响：仍正确配对 tool_use_id 并保留 content。
	tr := z3cToolResult(req)
	if tr == nil || tr.ToolUseID != "toolu_01A" || len(tr.Content) == 0 {
		t.Fatalf("工具结果本体被破坏：%+v", tr)
	}
}

// TestR527Z3CToolResultStatusFailedNoted：status:failed（等价 is_error:true，
// 二者不能同发）也须报注记。修复前 FAIL。
func TestR527Z3CToolResultStatusFailedNoted(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":256,"messages":[{"role":"user","content":[` +
		`{"type":"tool_result","tool_use_id":"toolu_01B","status":"failed","content":"boom"}` +
		`]}]}`
	_, notes := z3cDecode(t, body)
	if z3cStatusNote(notes) == "" {
		t.Fatalf("tool_result 携带 status:failed 却无生命周期态注记；notes=%v", notes)
	}
}

// TestR527Z3CToolResultStatusCountAggregated：两条 tool_result 各带 running/failed，
// 注记计数应为 2（聚合而非逐条叠报）。修复前 FAIL（无注记）。
func TestR527Z3CToolResultStatusCountAggregated(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":256,"messages":[{"role":"user","content":[` +
		`{"type":"tool_result","tool_use_id":"toolu_01C","status":"running","content":"a"},` +
		`{"type":"tool_result","tool_use_id":"toolu_01D","status":"failed","content":"b"}` +
		`]}]}`
	_, notes := z3cDecode(t, body)
	note := z3cStatusNote(notes)
	if note == "" {
		t.Fatalf("两条 tool_result 生命周期态无注记；notes=%v", notes)
	}
	if !strings.Contains(note, "2 tool result block") {
		t.Errorf("聚合计数应为 2，got %q", note)
	}
}

// TestR527Z3CToolResultStatusCompletedSilent 是对照组：status:completed 与缺省
// 语义等价（官方「Without status, the call ends ... as completed otherwise」），
// 不承载额外信息，不得报注记（规则 a）。修复前后均 PASS。
func TestR527Z3CToolResultStatusCompletedSilent(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":256,"messages":[{"role":"user","content":[` +
		`{"type":"tool_result","tool_use_id":"toolu_01E","status":"completed","content":"ok"}` +
		`]}]}`
	_, notes := z3cDecode(t, body)
	if n := z3cStatusNote(notes); n != "" {
		t.Fatalf("status:completed（默认等价）误报生命周期态注记：%q", n)
	}
}

// TestR527Z3CToolResultNoStatusSilent 是对照组：缺省 status 不得报注记。
// 修复前后均 PASS。
func TestR527Z3CToolResultNoStatusSilent(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":256,"messages":[{"role":"user","content":[` +
		`{"type":"tool_result","tool_use_id":"toolu_01F","content":"ok"}` +
		`]}]}`
	_, notes := z3cDecode(t, body)
	if n := z3cStatusNote(notes); n != "" {
		t.Fatalf("缺省 status 误报生命周期态注记：%q", n)
	}
}

// TestR527Z3CToolResultStatusEmptyShellSilent 是对照组：status 为空串/显式 null
// 是空壳，不得报注记（规则 a）。修复前后均 PASS。
func TestR527Z3CToolResultStatusEmptyShellSilent(t *testing.T) {
	for _, st := range []string{`"status":"",`, `"status":null,`} {
		body := `{"model":"claude-sonnet-4-5","max_tokens":256,"messages":[{"role":"user","content":[` +
			`{"type":"tool_result","tool_use_id":"toolu_01G",` + st + `"content":"ok"}` +
			`]}]}`
		_, notes := z3cDecode(t, body)
		if n := z3cStatusNote(notes); n != "" {
			t.Fatalf("空壳 status 误报生命周期态注记：%q", n)
		}
	}
}

// TestR527Z3CToolResultIsErrorPreserved 是对照组：既有 is_error:true（无 status）
// 仍保真进 IsError，且不触发生命周期态注记（锁定相邻路径不被本次修复扰动）。
// 修复前后均 PASS。
func TestR527Z3CToolResultIsErrorPreserved(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":256,"messages":[{"role":"user","content":[` +
		`{"type":"tool_result","tool_use_id":"toolu_01H","is_error":true,"content":"err"}` +
		`]}]}`
	req, notes := z3cDecode(t, body)
	tr := z3cToolResult(req)
	if tr == nil || !tr.IsError {
		t.Fatalf("is_error:true 未保真：%+v", tr)
	}
	if n := z3cStatusNote(notes); n != "" {
		t.Fatalf("is_error（无 status）误触发生命周期态注记：%q", n)
	}
}

// TestR527Z3CToolResultStatusWireUnchanged 是对照组：note-only 修复不改线形体——
// 带 status:running 的请求同族再编码后，tool_result 块仍只含既有键（status 不被
// 凭空写出），且 tool_use_id/content 保真。修复前后均 PASS（status 本就无槽位）。
func TestR527Z3CToolResultStatusWireUnchanged(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":256,"messages":[{"role":"user","content":[` +
		`{"type":"tool_result","tool_use_id":"toolu_01I","status":"running","content":"partial"}` +
		`]}]}`
	req, _ := z3cDecode(t, body)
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
	if strings.Contains(string(enc), `"status"`) {
		t.Fatalf("note-only 修复不应把 status 写回线形体：%s", enc)
	}
	if !strings.Contains(string(enc), `"tool_use_id":"toolu_01I"`) {
		t.Fatalf("tool_use_id 未保真：%s", enc)
	}
}
