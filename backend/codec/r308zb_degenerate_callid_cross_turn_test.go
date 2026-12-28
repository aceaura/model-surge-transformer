// Placement: backend/codec/r308zb_degenerate_callid_cross_turn_test.go
// Package clause: package codec_test
//
// Lane B（R308-W18）：Responses 退化 call_id 跨回合撞号导致工具结果错配。
//
// 兼容层（Bedrock Mantle 等）按每个响应重新计数生成退化 call_id（call_0、
// call_1……，见 responses.degenerateCallIDRe）。多轮历史回传时同一个 call_0
// 会在多个回合重复出现。调用侧已按各自条目 id（fc_…）区分，但结果侧此前用
// 「首写命中」的单值 map 解析 call_id，导致第二回合的结果错绑到第一回合的调用，
// 第二回合调用失去结果（Sanitize 进一步把它整条抹掉）。修复改为按原始 call_id
// 维护 FIFO 队列、逐个弹出配对。
//
// 运行包：go test ./codec -run TestR308ZB
// 修复前：TestR308ZBResponsesCrossTurnDegenerateCallIDPairsPerTurn 与
// TestR308ZBResponsesCrossTurnCustomToolCallPairsPerTurn 因运行时断言失败 FAIL；
// 其余对照 PASS。修复后全部 PASS。
package codec_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// r308zbPairing 解码 Responses 请求体，按出现顺序收集调用 id 与结果 id。
func r308zbPairing(t *testing.T, body string) (uses, results, notes []string) {
	t.Helper()
	ic, ok := codec.Inbound(codec.ProtocolResponses)
	if !ok {
		t.Fatal("responses inbound missing")
	}
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	for _, m := range req.Messages {
		for _, b := range m.Content {
			switch {
			case b.Type == ir.BlockToolUse && b.ToolUse != nil:
				uses = append(uses, b.ToolUse.ID)
			case b.Type == ir.BlockToolResult && b.ToolResult != nil:
				results = append(results, b.ToolResult.ToolUseID)
			}
		}
	}
	return uses, results, req.DecodeNotes
}

func r308zbHasRewriteNote(notes []string) bool {
	for _, n := range notes {
		if strings.HasPrefix(n, "rewrote tool call id") {
			return true
		}
	}
	return false
}

// TestR308ZBResponsesCrossTurnDegenerateCallIDPairsPerTurn 是核心失败断言：
// 两个回合各自产生 call_0（条目 id 唯一），结果须按 FIFO 各回各的调用。
// 修复前第二回合结果错绑到第一回合 id（FAIL）；修复后逐回合配对（PASS）。
func TestR308ZBResponsesCrossTurnDegenerateCallIDPairsPerTurn(t *testing.T) {
	body := `{"model":"m","input":[` +
		`{"type":"function_call","id":"fc_6810a1b2c3d4e5f6a1b2c3d4","call_id":"call_0","name":"get_weather","arguments":"{\"city\":\"Paris\"}"},` +
		`{"type":"function_call_output","call_id":"call_0","output":"sunny"},` +
		`{"type":"function_call","id":"fc_6810a1b2c3d4e5f6a1b2c3d5","call_id":"call_0","name":"get_weather","arguments":"{\"city\":\"Tokyo\"}"},` +
		`{"type":"function_call_output","call_id":"call_0","output":"rainy"}` +
		`]}`
	uses, results, notes := r308zbPairing(t, body)
	wantU := []string{"fc_6810a1b2c3d4e5f6a1b2c3d4", "fc_6810a1b2c3d4e5f6a1b2c3d5"}
	wantR := []string{"fc_6810a1b2c3d4e5f6a1b2c3d4", "fc_6810a1b2c3d4e5f6a1b2c3d5"}
	if strings.Join(uses, ",") != strings.Join(wantU, ",") {
		t.Errorf("调用 id = %v, want %v", uses, wantU)
	}
	if strings.Join(results, ",") != strings.Join(wantR, ",") {
		t.Errorf("跨回合结果错配：results = %v, want %v（第二回合结果应绑 fc_…c3d5 而非首个调用）", results, wantR)
	}
	if !r308zbHasRewriteNote(notes) {
		t.Errorf("应有 rewrote tool call id 注记: %v", notes)
	}
	diags := codec.DiagnosticsFromNotes(notes, "responses", "responses", codec.StageDecodeRequest)
	if codec.HasLoss(diags) {
		t.Errorf("回退属无损改写, 不应判有损: %+v", diags)
	}
}

// TestR308ZBResponsesCrossTurnCustomToolCallPairsPerTurn 是自定义工具同款失败断言：
// custom_tool_call 的退化 call_id 跨回合同样须 FIFO 配对（修复前 FAIL）。
func TestR308ZBResponsesCrossTurnCustomToolCallPairsPerTurn(t *testing.T) {
	body := `{"model":"m","input":[` +
		`{"type":"custom_tool_call","id":"ctc_6810a1b2c3d4e5f6a1b2c3d4","call_id":"call_0","name":"apply_patch","input":"p1"},` +
		`{"type":"custom_tool_call_output","call_id":"call_0","output":"done1"},` +
		`{"type":"custom_tool_call","id":"ctc_6810a1b2c3d4e5f6a1b2c3d5","call_id":"call_0","name":"apply_patch","input":"p2"},` +
		`{"type":"custom_tool_call_output","call_id":"call_0","output":"done2"}` +
		`]}`
	uses, results, _ := r308zbPairing(t, body)
	want := []string{"ctc_6810a1b2c3d4e5f6a1b2c3d4", "ctc_6810a1b2c3d4e5f6a1b2c3d5"}
	if strings.Join(uses, ",") != strings.Join(want, ",") || strings.Join(results, ",") != strings.Join(want, ",") {
		t.Errorf("自定义工具跨回合配对 = uses %v results %v, want %v / %v", uses, results, want, want)
	}
}

// TestR308ZBResponsesSingleTurnDistinctDegenerateCallID 是对照：同一回合内
// 退化 id 各不相同（call_0/call_1），修复前后都正确配对（PASS）。
func TestR308ZBResponsesSingleTurnDistinctDegenerateCallID(t *testing.T) {
	body := `{"model":"m","input":[` +
		`{"type":"function_call","id":"fc_6810a1b2c3d4e5f6a1b2c3e1","call_id":"call_0","name":"f1","arguments":"{}"},` +
		`{"type":"function_call","id":"fc_6810a1b2c3d4e5f6a1b2c3e2","call_id":"call_1","name":"f2","arguments":"{}"},` +
		`{"type":"function_call_output","call_id":"call_0","output":"r1"},` +
		`{"type":"function_call_output","call_id":"call_1","output":"r2"}` +
		`]}`
	uses, results, _ := r308zbPairing(t, body)
	want := []string{"fc_6810a1b2c3d4e5f6a1b2c3e1", "fc_6810a1b2c3d4e5f6a1b2c3e2"}
	if strings.Join(uses, ",") != strings.Join(want, ",") || strings.Join(results, ",") != strings.Join(want, ",") {
		t.Errorf("单回合配对 = uses %v results %v, want %v / %v", uses, results, want, want)
	}
}

// TestR308ZBResponsesNormalCallIDPreserved 是对照：非退化 call_id 优先于条目 id，
// 修复前后都原样保留、配对不变（PASS）。
func TestR308ZBResponsesNormalCallIDPreserved(t *testing.T) {
	body := `{"model":"m","input":[` +
		`{"type":"function_call","id":"fc_6810a1b2c3d4e5f6a1b2c3f1","call_id":"callWx9kLm2pQ7","name":"f","arguments":"{}"},` +
		`{"type":"function_call_output","call_id":"callWx9kLm2pQ7","output":"r"}` +
		`]}`
	uses, results, notes := r308zbPairing(t, body)
	if strings.Join(uses, ",") != "callWx9kLm2pQ7" || strings.Join(results, ",") != "callWx9kLm2pQ7" {
		t.Errorf("正常 call_id 被改写 = uses %v results %v", uses, results)
	}
	if r308zbHasRewriteNote(notes) {
		t.Errorf("正常 call_id 不应报回退注记: %v", notes)
	}
}
