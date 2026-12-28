// Placement: backend/codec/responses/r356fb_refusal_status_test.go
// Package:   responses (internal package test; 与 encode_stream.go 同包，
//            直接使用 EncodeResponse / newStreamEncoder / encodeAll 内部入口)
// Candidate: W34 Lane B (TestR356FB* / helper r356fb)
// 配套生产补丁: patch/candidateB.diff (backend/codec/responses/encode_stream.go)

package responses

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// 轮次356 W34 Lane B：Chat 上游拒答的官方形态是 finish_reason="stop" + 拒绝正文
// （message.refusal / content[].refusal），解码成 IR.StopReason=end_turn + BlockRefusal。
// anthropic 出站有 sawRefusalBlock 补偿（r178）把 end_turn/空 升成 content_filter
// （线上 stop_reason="refusal"）；responses 入站有 outputHasRefusal 把 completed+拒答
// 判成 content_filter（r323qc / refusal_done_stop）。唯独 responses 出站此前只按
// IR.StopReason 投影 status：同一次拒答经 chat 上游 → responses 客户端拿到
// status="completed"（正常完成），与 anthropic 客户端的 refusal、responses 上游入站
// 的 content_filter 分叉——违反 outputHasRefusal 注释明确要求的「同一次拒答在不同
// 协议上得到相同 stop_reason」。客户端据 status=completed 把拒答当最终答案继续往下走。
//
// 修复：responses 出站（非流式 EncodeResponse + 流式 finish）镜像 anthropic 补偿——
// 输出含 BlockRefusal 且停因为 end_turn/空 时升 content_filter，renderStatus 投影成
// status=incomplete / incomplete_details.reason=content_filter。更强停因（max_tokens
// 等）不被覆盖（截断/预算语义优先）；无拒绝块的 end_turn 仍 completed。拒绝正文走
// 本族原生 refusal part（caps.Refusal=true），不降级、不另报注记。

func r356fbRefusalResp(sr ir.StopReason) *ir.Response {
	return &ir.Response{
		ID: "resp_Wx9kLm2pQ7", Model: "gpt-4o", StopReason: sr,
		Content: []ir.Block{{Type: ir.BlockRefusal, Text: "I cannot help with that."}},
	}
}

// r356fbTerminalResp 从编好的帧串里取终止帧（response.completed / response.incomplete）
// 内嵌的 response 对象。
func r356fbTerminalResp(t *testing.T, raw string) map[string]any {
	t.Helper()
	var terminal map[string]any
	for _, line := range strings.Split(raw, "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line[len("data: "):]), &m); err != nil {
			continue
		}
		if ty, _ := m["type"].(string); ty == "response.completed" || ty == "response.incomplete" {
			terminal = m
		}
	}
	if terminal == nil {
		t.Fatalf("no terminal response frame in:\n%s", raw)
	}
	resp, _ := terminal["response"].(map[string]any)
	if resp == nil {
		t.Fatalf("terminal frame has no response object: %v", terminal)
	}
	return resp
}

func r356fbAssertContentFilter(t *testing.T, resp map[string]any, context string) {
	t.Helper()
	if resp["status"] != "incomplete" {
		t.Errorf("%s status=%v, want incomplete", context, resp["status"])
	}
	id, _ := resp["incomplete_details"].(map[string]any)
	if id == nil || id["reason"] != "content_filter" {
		t.Errorf("%s incomplete_details=%v, want reason content_filter", context, resp["incomplete_details"])
	}
}

// 核心（非流式）：end_turn / 空 + 拒绝块 → status=incomplete/content_filter，拒绝正文保全。
func TestR356FBRefusalEndTurnNonStreamIncomplete(t *testing.T) {
	for _, sr := range []ir.StopReason{ir.StopEndTurn, ""} {
		b, err := EncodeResponse(r356fbRefusalResp(sr))
		if err != nil {
			t.Fatalf("EncodeResponse(sr=%q): %v", sr, err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		r356fbAssertContentFilter(t, m, "nonstream sr="+string(sr))
		if !strings.Contains(string(b), `"type":"refusal"`) ||
			!strings.Contains(string(b), "I cannot help with that.") {
			t.Errorf("refusal part lost (sr=%q): %s", sr, b)
		}
	}
}

// 核心（流式）：EvMessageDelta(end_turn) + 拒绝块 → 终止帧 response.incomplete/content_filter。
func TestR356FBRefusalEndTurnStreamIncomplete(t *testing.T) {
	for _, sr := range []ir.StopReason{ir.StopEndTurn, ""} {
		raw := encodeAll(t,
			ir.Event{Type: ir.EvMessageStart, MessageID: "resp_Wx9kLm2pQ7", Model: "gpt-4o"},
			ir.Event{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockRefusal}},
			ir.Event{Type: ir.EvTextDelta, Index: 0, Text: "I cannot help with that."},
			ir.Event{Type: ir.EvBlockStop, Index: 0},
			ir.Event{Type: ir.EvMessageDelta, StopReason: sr},
			ir.Event{Type: ir.EvMessageStop},
		)
		resp := r356fbTerminalResp(t, raw)
		r356fbAssertContentFilter(t, resp, "stream sr="+string(sr))
		if !strings.Contains(raw, "I cannot help with that.") {
			t.Errorf("refusal text lost (sr=%q):\n%s", sr, raw)
		}
	}
}

// 对照 1：无拒绝块的 end_turn 仍 completed（补偿不误伤正常作答）。
func TestR356FBControlPlainTextEndTurnStaysCompleted(t *testing.T) {
	resp := &ir.Response{ID: "resp_Wx9kLm2pQ7", Model: "gpt-4o", StopReason: ir.StopEndTurn,
		Content: []ir.Block{{Type: ir.BlockText, Text: "Here is the answer."}}}
	b, err := EncodeResponse(resp)
	if err != nil {
		t.Fatalf("EncodeResponse: %v", err)
	}
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if m["status"] != "completed" {
		t.Errorf("plain end_turn status=%v, want completed", m["status"])
	}
	raw := encodeAll(t,
		ir.Event{Type: ir.EvMessageStart, MessageID: "resp_Wx9kLm2pQ7", Model: "gpt-4o"},
		ir.Event{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockText}},
		ir.Event{Type: ir.EvTextDelta, Index: 0, Text: "Here is the answer."},
		ir.Event{Type: ir.EvBlockStop, Index: 0},
		ir.Event{Type: ir.EvMessageDelta, StopReason: ir.StopEndTurn},
		ir.Event{Type: ir.EvMessageStop},
	)
	if got := r356fbTerminalResp(t, raw)["status"]; got != "completed" {
		t.Errorf("stream plain end_turn status=%v, want completed", got)
	}
}

// 对照 2：更强停因 max_tokens 即便伴随拒绝块也不被覆盖（截断语义优先，
// 与 anthropic r178 max_tokens-wins 同口径）。
func TestR356FBControlMaxTokensWinsOverRefusal(t *testing.T) {
	resp := r356fbRefusalResp(ir.StopMaxTokens)
	b, err := EncodeResponse(resp)
	if err != nil {
		t.Fatalf("EncodeResponse: %v", err)
	}
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if m["status"] != "incomplete" {
		t.Fatalf("max_tokens status=%v, want incomplete", m["status"])
	}
	id, _ := m["incomplete_details"].(map[string]any)
	if id == nil || id["reason"] != "max_output_tokens" {
		t.Errorf("max_tokens must win over refusal, incomplete_details=%v", m["incomplete_details"])
	}
	raw := encodeAll(t,
		ir.Event{Type: ir.EvMessageStart, MessageID: "resp_Wx9kLm2pQ7", Model: "gpt-4o"},
		ir.Event{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockRefusal}},
		ir.Event{Type: ir.EvTextDelta, Index: 0, Text: "I cannot help with that."},
		ir.Event{Type: ir.EvBlockStop, Index: 0},
		ir.Event{Type: ir.EvMessageDelta, StopReason: ir.StopMaxTokens},
		ir.Event{Type: ir.EvMessageStop},
	)
	id2, _ := r356fbTerminalResp(t, raw)["incomplete_details"].(map[string]any)
	if id2 == nil || id2["reason"] != "max_output_tokens" {
		t.Errorf("stream max_tokens must win over refusal, incomplete_details=%v", id2)
	}
}

// 对照 3：已是 content_filter 的拒绝响应保持 content_filter（本族原值，不被改写）。
func TestR356FBControlContentFilterRefusalUnchanged(t *testing.T) {
	b, err := EncodeResponse(r356fbRefusalResp(ir.StopContentFilter))
	if err != nil {
		t.Fatalf("EncodeResponse: %v", err)
	}
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	r356fbAssertContentFilter(t, m, "content_filter")
}
