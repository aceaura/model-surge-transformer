package codec_test

// Placement: backend/codec/responses_tool_usage_test.go
// Package: codec_test
//
// responses 响应对象携带托管工具用量回执。官方 response.tool_usage
// （openai/types/responses/response.py，ToolUsage，"Usage reported by hosted tools,
// separate from base model usage"）单独汇总托管工具消耗：image_gen 汇总图像生成调用
// 的 token 量（input/output/total_tokens 及模态细分），web_search.num_requests 计联网
// 搜索计费次数。它与基础模型 usage 分账——基础模型 usage 已建模带回，托管工具用量却
// 无 IR 槽位（ir.Usage 只装基础模型 token 维）。基线 wireResponse 未建模该键→
// json.Unmarshal 静默吞掉、零注记，客户端无从对账托管工具成本；而 anthropic 同维的
// usage.server_tool_use（web_search_requests/web_fetch_requests）已建模带回，纪律不一致。
//
// 以下钉住 note-only 加性修复：真载荷（含 image_gen/web_search 子对象的对象）经独立
// 构造器 ToolUsageDropNote 报出（流式按响应级跨帧去重计 1，非流式同判据规则 b），
// 正文与停因照常不受影响；null/缺省/空对象/全 null 子对象空壳不算真载荷（规则 a），
// 且畸形值不新增拒绝路径；无 tool_usage 的正常响应不误报。与 HostedOutputItemsNote
// （托管输出项内容不可见）分账：本注记报托管工具用量回执（计费/成本归因维度）蒸发。

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

const (
	x3ToolUsageMarker  = "dropped the hosted-tool usage receipt"
	x3ToolUsageOneSub  = "from 1 response(s)"
	x3ToolUsageOutput  = `"output":[{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Hi","annotations":[]}]}]`
	x3ToolUsageUsage   = `"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0},"output_tokens_details":{"reasoning_tokens":0}}`
	x3ToolUsageObj     = `"tool_usage":{"image_gen":{"input_tokens":100,"input_tokens_details":{"image_tokens":50,"text_tokens":50},"output_tokens":200,"total_tokens":300},"web_search":{"num_requests":3}}`
	x3ToolUsageBody    = `{"id":"resp_X3TU","object":"response","created_at":1700000000,"model":"gpt-4o","status":"completed",` + x3ToolUsageOutput + `,` + x3ToolUsageUsage + `,` + x3ToolUsageObj + `}`
	x3ToolUsageNull    = `{"id":"resp_X3TU","object":"response","created_at":1700000000,"model":"gpt-4o","status":"completed",` + x3ToolUsageOutput + `,` + x3ToolUsageUsage + `,"tool_usage":null}`
	x3ToolUsageEmpty   = `{"id":"resp_X3TU","object":"response","created_at":1700000000,"model":"gpt-4o","status":"completed",` + x3ToolUsageOutput + `,` + x3ToolUsageUsage + `,"tool_usage":{}}`
	x3ToolUsageNullSub = `{"id":"resp_X3TU","object":"response","created_at":1700000000,"model":"gpt-4o","status":"completed",` + x3ToolUsageOutput + `,` + x3ToolUsageUsage + `,"tool_usage":{"image_gen":null,"web_search":null}}`
	x3ToolUsageAbsent  = `{"id":"resp_X3TU","object":"response","created_at":1700000000,"model":"gpt-4o","status":"completed",` + x3ToolUsageOutput + `,` + x3ToolUsageUsage + `}`
	x3ToolUsageCreated = `{"type":"response.created","response":{"id":"resp_X3TU","object":"response","created_at":1700000000,"model":"gpt-4o","status":"in_progress","output":[],` + x3ToolUsageObj + `}}`
	x3ToolUsageDone    = `{"type":"response.completed","response":{"id":"resp_X3TU","object":"response","created_at":1700000000,"model":"gpt-4o","status":"completed",` + x3ToolUsageOutput + `,` + x3ToolUsageUsage + `,` + x3ToolUsageObj + `}}`
)

func x3ToolUsageHasNote(notes []string, sub string) bool {
	for _, n := range notes {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

func x3ToolUsageNonStream(t *testing.T, body string) (*ir.Response, []string) {
	t.Helper()
	oc, ok := codec.Outbound("responses")
	if !ok {
		t.Fatal("responses outbound missing")
	}
	ld, ok := oc.(codec.LossyResponseDecoder)
	if !ok {
		t.Fatal("responses outbound does not implement LossyResponseDecoder")
	}
	resp, notes, err := ld.DecodeResponseLossy([]byte(body))
	if err != nil {
		t.Fatalf("responses DecodeResponseLossy: %v", err)
	}
	return resp, notes
}

func x3ToolUsageStreamNotes(t *testing.T, frames ...[2]string) []string {
	t.Helper()
	oc, ok := codec.Outbound("responses")
	if !ok {
		t.Fatal("responses outbound missing")
	}
	dec := oc.NewStreamDecoder()
	for _, f := range frames {
		if _, err := dec.Feed(f[0], f[1]); err != nil {
			t.Fatalf("responses stream Feed %q: %v", f[0], err)
		}
	}
	dec.Finish()
	sn, ok := dec.(codec.StreamNotes)
	if !ok {
		t.Fatal("responses stream decoder does not implement StreamNotes")
	}
	return sn.Notes()
}

// TestR521X3ResponsesToolUsageNonStream 非流式：真载荷 tool_usage 必须经独立注记报出。
func TestR521X3ResponsesToolUsageNonStream(t *testing.T) {
	resp, notes := x3ToolUsageNonStream(t, x3ToolUsageBody)
	if !x3ToolUsageHasNote(notes, x3ToolUsageMarker) || !x3ToolUsageHasNote(notes, x3ToolUsageOneSub) {
		t.Fatalf("tool_usage note missing, notes=%v", notes)
	}
	if resp.StopReason != ir.StopEndTurn {
		t.Fatalf("stop reason changed to %q", resp.StopReason)
	}
	if len(resp.Content) != 1 || resp.Content[0].Text != "Hi" {
		t.Fatalf("content changed: %+v", resp.Content)
	}
}

// TestR521X3ResponsesToolUsageStream 流式：response.completed 携带回执同样报出（规则 b）。
func TestR521X3ResponsesToolUsageStream(t *testing.T) {
	notes := x3ToolUsageStreamNotes(t, [2]string{"response.completed", x3ToolUsageDone})
	if !x3ToolUsageHasNote(notes, x3ToolUsageMarker) || !x3ToolUsageHasNote(notes, x3ToolUsageOneSub) {
		t.Fatalf("stream tool_usage note missing, notes=%v", notes)
	}
}

// TestR521X3ResponsesToolUsageShells 空壳（null/缺省/空对象/全 null 子对象）不计（规则 a）。
func TestR521X3ResponsesToolUsageShells(t *testing.T) {
	for _, body := range []string{x3ToolUsageNull, x3ToolUsageEmpty, x3ToolUsageNullSub, x3ToolUsageAbsent} {
		resp, notes := x3ToolUsageNonStream(t, body)
		if x3ToolUsageHasNote(notes, x3ToolUsageMarker) {
			t.Fatalf("empty shell reported: notes=%v body=%s", notes, body)
		}
		if resp.StopReason != ir.StopEndTurn {
			t.Fatalf("shell stop reason changed: %q", resp.StopReason)
		}
	}
}

// TestR521X3ResponsesToolUsageDedup 流式跨帧去重：created/completed 多帧重复携带
// 同一份回执只报一次。
func TestR521X3ResponsesToolUsageDedup(t *testing.T) {
	notes := x3ToolUsageStreamNotes(t,
		[2]string{"response.created", x3ToolUsageCreated},
		[2]string{"response.completed", x3ToolUsageDone},
	)
	n := 0
	for _, note := range notes {
		if strings.Contains(note, x3ToolUsageMarker) {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("tool_usage note count = %d, want 1 (cross-frame dedup), notes=%v", n, notes)
	}
}
