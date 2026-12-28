package responses

// Placement: backend/codec/responses/r335ma_failed_receipts_test.go
//
// W27 Lane A：流中途错误经 IR 到 responses 客户端时，response.failed 的
// response 对象必须与 completed/incomplete 终态帧同源携带响应级回执
// （service_tier 计费档位 / metadata 客户端关联键值 / moderation /
// prompt_cache_diagnostics）。此前 failedFrames 另起裸对象，只带
// id/object/model/status/created_at/error/usage，失败前上游已回显的
// 回执被静默丢掉——失败回合比成功回合少一维计费与对账信息。

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// r335maFrame 是一帧解出的 SSE data JSON。
type r335maFrame struct {
	Type string
	Data map[string]json.RawMessage
}

// r335maFrames 把编码器产出的 SSE 帧逐帧解成 {type, data}。
func r335maFrames(t *testing.T, chunks [][]byte) []r335maFrame {
	t.Helper()
	var out []r335maFrame
	for _, c := range chunks {
		for _, line := range strings.Split(string(c), "\n") {
			line = strings.TrimSpace(line)
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			var m map[string]json.RawMessage
			if err := json.Unmarshal([]byte(payload), &m); err != nil {
				t.Fatalf("bad SSE data %q: %v", payload, err)
			}
			var typ string
			_ = json.Unmarshal(m["type"], &typ)
			out = append(out, r335maFrame{Type: typ, Data: m})
		}
	}
	return out
}

// r335maResponseOf 取终态帧里的 response 对象。
func r335maResponseOf(t *testing.T, frames []r335maFrame, kind string) map[string]json.RawMessage {
	t.Helper()
	for _, f := range frames {
		if f.Type != kind {
			continue
		}
		var resp map[string]json.RawMessage
		if err := json.Unmarshal(f.Data["response"], &resp); err != nil {
			t.Fatalf("%s response not an object: %v", kind, err)
		}
		return resp
	}
	t.Fatalf("missing %s frame in %+v", kind, frames)
	return nil
}

// r335maPush 喂一个事件并收集帧。
func r335maPush(t *testing.T, e *streamEncoder, ev ir.Event) [][]byte {
	t.Helper()
	out, err := e.Encode(ev)
	if err != nil {
		t.Fatalf("Encode(%s): %v", ev.Type, err)
	}
	return out
}

// r335maModerationJSON / r335maCacheJSON 是官方形状的回执载荷：moderation
// 的 input/output 双槽 moderation_result、prompt_cache_diagnostics 的
// type 判别联合（cache_miss）。用官方形状而非任意 JSON，保证 SDK 黑盒
// 夹具与回归断言同一份字节，透传保真按逐字相等验。
const r335maModerationJSON = `{"input":{"type":"moderation_result","flagged":false,"categories":{},"category_applied_input_types":{},"category_scores":{},"model":"omni-moderation-latest"},"output":{"type":"moderation_result","flagged":false,"categories":{},"category_applied_input_types":{},"category_scores":{},"model":"omni-moderation-latest"}}`

const r335maCacheJSON = `{"type":"cache_miss","cache_missed_tokens":7,"reason":"input_changed"}`

// r335maReceiptStart 是带回执的 message_start：档位 priority、客户端关联
// 键值、审核结果与提示缓存诊断都在错误发生之前抵达。
func r335maReceiptStart() ir.Event {
	return ir.Event{
		Type:                   ir.EvMessageStart,
		MessageID:              "resp_r335ma",
		Model:                  "gpt-test",
		ServiceTier:            "priority",
		Metadata:               map[string]string{"order": "o-335"},
		Moderation:             json.RawMessage(r335maModerationJSON),
		PromptCacheDiagnostics: json.RawMessage(r335maCacheJSON),
	}
}

// r335maAssertReceipts 断言 response 对象携带全部四维回执。
func r335maAssertReceipts(t *testing.T, resp map[string]json.RawMessage, ctx string) {
	t.Helper()
	var tier string
	_ = json.Unmarshal(resp["service_tier"], &tier)
	if tier != "priority" {
		t.Errorf("%s: service_tier = %q, want priority (resp=%s)", ctx, tier, resp)
	}
	var meta map[string]string
	if err := json.Unmarshal(resp["metadata"], &meta); err != nil || meta["order"] != "o-335" {
		t.Errorf("%s: metadata lost: %s (err=%v)", ctx, resp["metadata"], err)
	}
	if string(resp["moderation"]) != r335maModerationJSON {
		t.Errorf("%s: moderation lost: %s", ctx, resp["moderation"])
	}
	if string(resp["prompt_cache_diagnostics"]) != r335maCacheJSON {
		t.Errorf("%s: prompt_cache_diagnostics lost: %s", ctx, resp["prompt_cache_diagnostics"])
	}
}

// TestR335MAFailedKeepsResponseReceipts 是核心回归：错误前抵达的响应级
// 回执必须随 response.failed 带出。修复前 failedFrames 另起裸对象，四维全丢。
func TestR335MAFailedKeepsResponseReceipts(t *testing.T) {
	e := newStreamEncoder()
	var chunks [][]byte
	chunks = append(chunks, r335maPush(t, e, r335maReceiptStart())...)
	chunks = append(chunks, r335maPush(t, e, ir.Event{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockText}})...)
	chunks = append(chunks, r335maPush(t, e, ir.Event{Type: ir.EvTextDelta, Index: 0, Text: "partial"})...)
	chunks = append(chunks, r335maPush(t, e, ir.Event{Type: ir.EvError, Err: ir.NewError(ir.ErrUpstream, 529, "overloaded_error", "upstream overloaded")})...)
	chunks = append(chunks, e.Finish()...)

	frames := r335maFrames(t, chunks)
	resp := r335maResponseOf(t, frames, "response.failed")
	r335maAssertReceipts(t, resp, "response.failed")
	// output items 刻意不重复带（既有设计）：客户端已逐帧收到。官方 required
	// 形状恒写 output 数组，这里断言它是空数组而非条目重发。
	if string(resp["output"]) != "[]" {
		t.Errorf("response.failed must not re-emit output items: %s", resp["output"])
	}
	var status string
	_ = json.Unmarshal(resp["status"], &status)
	if status != "failed" {
		t.Errorf("status = %q, want failed", status)
	}
}

// TestR335MACompletedKeepsResponseReceipts 是对照组：成功终态帧本来就带
// 回执（snapshot 路径），修复前后都必须 PASS，证明回归只动失败路径。
func TestR335MACompletedKeepsResponseReceipts(t *testing.T) {
	e := newStreamEncoder()
	var chunks [][]byte
	chunks = append(chunks, r335maPush(t, e, r335maReceiptStart())...)
	chunks = append(chunks, r335maPush(t, e, ir.Event{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockText}})...)
	chunks = append(chunks, r335maPush(t, e, ir.Event{Type: ir.EvTextDelta, Index: 0, Text: "done"})...)
	chunks = append(chunks, r335maPush(t, e, ir.Event{Type: ir.EvMessageDelta, StopReason: ir.StopEndTurn})...)
	chunks = append(chunks, r335maPush(t, e, ir.Event{Type: ir.EvMessageStop})...)
	chunks = append(chunks, e.Finish()...)

	frames := r335maFrames(t, chunks)
	resp := r335maResponseOf(t, frames, "response.completed")
	r335maAssertReceipts(t, resp, "response.completed")
}

// TestR335MAFailedWithoutReceiptsStaysLean 是对照组：上游没给回执时
// response.failed 不得凭空造键（omitempty 形状修复前后逐字一致）。
func TestR335MAFailedWithoutReceiptsStaysLean(t *testing.T) {
	e := newStreamEncoder()
	var chunks [][]byte
	chunks = append(chunks, r335maPush(t, e, ir.Event{Type: ir.EvMessageStart, MessageID: "resp_lean", Model: "gpt-test"})...)
	chunks = append(chunks, r335maPush(t, e, ir.Event{Type: ir.EvError, Err: ir.NewError(ir.ErrUpstream, 500, "", "boom")})...)
	chunks = append(chunks, e.Finish()...)

	frames := r335maFrames(t, chunks)
	resp := r335maResponseOf(t, frames, "response.failed")
	for _, key := range []string{"service_tier", "metadata", "moderation", "prompt_cache_diagnostics", "completed_at"} {
		if _, ok := resp[key]; ok {
			t.Errorf("response.failed invented %s without upstream receipt: %s", key, resp[key])
		}
	}
	// 官方 required 的 output 恒为空数组（无条目可重发）。
	if string(resp["output"]) != "[]" {
		t.Errorf("lean response.failed output = %s, want []", resp["output"])
	}
}

// TestR335MACrossFamilyAnthropicErrorKeepsTier 是跨族端到端：anthropic 上游
// message_start 回显 usage.service_tier=priority，流中段 error 事件
// （overloaded_error）经 IR 到 responses 客户端，response.failed 必须保住
// 计费档位。修复前这一维在失败路径静默蒸发。
func TestR335MACrossFamilyAnthropicErrorKeepsTier(t *testing.T) {
	up, ok := codec.Outbound("anthropic")
	if !ok {
		t.Fatal("anthropic outbound not registered")
	}
	dec := up.NewStreamDecoder()
	e := newStreamEncoder()
	var chunks [][]byte
	feed := func(event, data string) {
		evs, err := dec.Feed(event, data)
		if err != nil {
			t.Fatalf("Feed(%s): %v", event, err)
		}
		for _, ev := range evs {
			chunks = append(chunks, r335maPush(t, e, ev)...)
		}
	}
	feed("message_start", `{"type":"message_start","message":{"id":"msg_r335ma","model":"claude-test","role":"assistant","usage":{"input_tokens":10,"service_tier":"priority"}}}`)
	feed("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)
	feed("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial"}}`)
	feed("error", `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`)
	for _, ev := range dec.Finish() {
		chunks = append(chunks, r335maPush(t, e, ev)...)
	}
	chunks = append(chunks, e.Finish()...)

	frames := r335maFrames(t, chunks)
	resp := r335maResponseOf(t, frames, "response.failed")
	var tier string
	_ = json.Unmarshal(resp["service_tier"], &tier)
	if tier != "priority" {
		t.Errorf("cross-family response.failed service_tier = %q, want priority (resp=%s)", tier, resp)
	}
	if string(resp["output"]) != "[]" {
		t.Errorf("response.failed must not re-emit output items: %s", resp["output"])
	}
}
