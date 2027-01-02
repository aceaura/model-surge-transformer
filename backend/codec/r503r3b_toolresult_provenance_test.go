// Placement: backend/codec/r503r3b_toolresult_provenance_test.go
// Package clause: package codec_test
//
// Lane B：Responses 请求历史里 function_call_output /
// custom_tool_call_output 结果条目携带的 caller/name/namespace 发起方/工具名/
// 命名空间标记被入站解码静默丢弃，零注记。
//
// 官方 response_input_item_param.FunctionCallOutput 有 caller/name/namespace 三键
// （caller 是 union direct{type}|program{caller_id,type}），响应模型
// ResponseFunctionToolCallOutputItem 同样回传这三键——上游 store=true 链上产出、
// 客户端续话时原样 resend 进 input。调用条目（function_call/custom_tool_call）的
// caller/namespace/async 已由 ToolUse.ResponsesCaller/ResponsesNamespace 同族保真，
// 但结果条目 ir.ToolResult 没有对应槽位，decode_request.go 的 output 分支只读
// CallID/Output，三维入站即蒸发，连同族 responses→responses 往返也丢，且无任何
// DecodeNotes / DescribeLossy 说明。修复为请求侧注记（与 noteNonURLCites 同款
// DecodeNotes 通道）：真实载荷（三维任一非空）计数报出，空壳（全缺）静默。
//
// 运行包：go test ./codec -run TestR503R3B -count=1 -v
// 修复前：TestR503R3BFunctionCallOutputProvenanceNoted 等核心断言因运行时缺注记
// FAIL；对照组（空壳/调用条目保真）PASS。修复后全部 PASS。
package codec_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// r503r3bDecode 解码 Responses 请求体，返回 IR 与请求侧注记。
func r503r3bDecode(t *testing.T, body string) (*ir.Request, []string) {
	t.Helper()
	ic, ok := codec.Inbound(codec.ProtocolResponses)
	if !ok {
		t.Fatal("responses inbound missing")
	}
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	return req, req.DecodeNotes
}

// r503r3bProvenanceNote 找出结果条目 provenance 丢损注记（含计数）。
func r503r3bProvenanceNote(notes []string) string {
	for _, n := range notes {
		if strings.Contains(n, "caller/name/namespace provenance marker") &&
			strings.Contains(n, "tool result item") {
			return n
		}
	}
	return ""
}

// TestR503R3BFunctionCallOutputProvenanceNoted 是核心失败断言：function_call_output
// 带 caller/name/namespace 时须报一条结果 provenance 丢损注记。修复前零注记 FAIL。
func TestR503R3BFunctionCallOutputProvenanceNoted(t *testing.T) {
	body := `{"model":"m","input":[` +
		`{"type":"function_call","call_id":"call_R3b9kLm2p","name":"get_weather","arguments":"{\"city\":\"SF\"}"},` +
		`{"type":"function_call_output","call_id":"call_R3b9kLm2p","output":"{\"temp\":72}",` +
		`"name":"get_weather","namespace":"tools.weather","caller":{"type":"program","caller_id":"prog_R3b9kLm2p"}}` +
		`]}`
	req, notes := r503r3bDecode(t, body)
	note := r503r3bProvenanceNote(notes)
	if note == "" {
		t.Fatalf("function_call_output 携带 caller/name/namespace 却无 provenance 丢损注记；notes=%v", notes)
	}
	if !strings.Contains(note, "1 tool result item") {
		t.Errorf("注记计数应为 1，got %q", note)
	}
	// 结果本体不受影响：仍正确配对 call_id 并保留 output 文本。
	var tr *ir.ToolResult
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.ToolResult != nil {
				tr = b.ToolResult
			}
		}
	}
	if tr == nil || tr.ToolUseID != "call_R3b9kLm2p" {
		t.Fatalf("工具结果配对被破坏：%+v", tr)
	}
}

// TestR503R3BCustomToolCallOutputProvenanceNoted：custom_tool_call_output 的 caller
// 也须报注记（官方 ResponseCustomToolCallOutputParam.caller，union direct|program）。
// 修复前 FAIL。
func TestR503R3BCustomToolCallOutputProvenanceNoted(t *testing.T) {
	body := `{"model":"m","input":[` +
		`{"type":"custom_tool_call","call_id":"call_R3b9kLm2q","name":"lookup","input":"q"},` +
		`{"type":"custom_tool_call_output","call_id":"call_R3b9kLm2q","output":"done",` +
		`"caller":{"type":"direct"}}` +
		`]}`
	_, notes := r503r3bDecode(t, body)
	if r503r3bProvenanceNote(notes) == "" {
		t.Fatalf("custom_tool_call_output 携带 caller 却无 provenance 注记；notes=%v", notes)
	}
}

// TestR503R3BProvenanceCountAggregated：两条结果条目各带 provenance，注记计数应为 2
// （聚合而非逐条叠报）。修复前 FAIL（无注记）。
func TestR503R3BProvenanceCountAggregated(t *testing.T) {
	body := `{"model":"m","input":[` +
		`{"type":"function_call_output","call_id":"call_R3b9kLm2r","output":"a","namespace":"ns.a"},` +
		`{"type":"function_call_output","call_id":"call_R3b9kLm2s","output":"b","caller":{"type":"direct"}}` +
		`]}`
	_, notes := r503r3bDecode(t, body)
	note := r503r3bProvenanceNote(notes)
	if note == "" {
		t.Fatalf("两条结果 provenance 无注记；notes=%v", notes)
	}
	if !strings.Contains(note, "2 tool result item") {
		t.Errorf("聚合计数应为 2，got %q", note)
	}
}

// TestR503R3BNameOnlyProvenanceNoted：仅 name（无 caller/namespace）也是官方键，
// 须报注记。修复前 FAIL。
func TestR503R3BNameOnlyProvenanceNoted(t *testing.T) {
	body := `{"model":"m","input":[` +
		`{"type":"function_call_output","call_id":"call_R3b9kLm2t","output":"x","name":"get_weather"}` +
		`]}`
	_, notes := r503r3bDecode(t, body)
	if r503r3bProvenanceNote(notes) == "" {
		t.Fatalf("仅 name 的结果条目无 provenance 注记；notes=%v", notes)
	}
}

// TestR503R3BEmptyShellSilent 是对照组：结果条目三维全缺（空壳）不得报 provenance
// 注记（规则 a：空壳静默）。修复前后均 PASS。
func TestR503R3BEmptyShellSilent(t *testing.T) {
	body := `{"model":"m","input":[` +
		`{"type":"function_call","call_id":"call_R3b9kLm2u","name":"f","arguments":"{}"},` +
		`{"type":"function_call_output","call_id":"call_R3b9kLm2u","output":"ok"}` +
		`]}`
	_, notes := r503r3bDecode(t, body)
	if n := r503r3bProvenanceNote(notes); n != "" {
		t.Fatalf("空壳结果条目误报 provenance 注记：%q", n)
	}
}

// TestR503R3BCallItemProvenancePreserved 是对照组：调用条目（function_call）的
// caller/namespace 仍由 ToolUse 同族保真，且不得触发「结果」provenance 注记
// （锁定相邻路径不被本次修复扰动）。修复前后均 PASS。
func TestR503R3BCallItemProvenancePreserved(t *testing.T) {
	body := `{"model":"m","input":[` +
		`{"type":"function_call","call_id":"call_R3b9kLm2v","name":"f","arguments":"{}",` +
		`"namespace":"ns.f","caller":{"type":"program","caller_id":"prog_R3b9kLm2v"}},` +
		`{"type":"function_call_output","call_id":"call_R3b9kLm2v","output":"ok"}` +
		`]}`
	req, notes := r503r3bDecode(t, body)
	var tu *ir.ToolUse
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.ToolUse != nil {
				tu = b.ToolUse
			}
		}
	}
	if tu == nil || tu.ResponsesNamespace != "ns.f" || len(tu.ResponsesCaller) == 0 {
		t.Fatalf("调用条目 provenance 未保真：%+v", tu)
	}
	if n := r503r3bProvenanceNote(notes); n != "" {
		t.Fatalf("调用条目 provenance 误触发结果注记：%q", n)
	}
}
