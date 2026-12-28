package anthropic_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// r305yaFeed 把一组 (event, data) 帧喂给 anthropic 出站流解码器，收尾 Finish，
// 返回全部 IR 事件与解码器（供 TerminalInfo / Notes 断言）。自包含，不依赖
// 其它测试文件的 helper。
func r305yaFeed(t *testing.T, frames [][2]string) ([]ir.Event, codec.StreamDecoder) {
	t.Helper()
	oc, ok := codec.Outbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("anthropic outbound missing")
	}
	sd := oc.NewStreamDecoder()
	var all []ir.Event
	for _, f := range frames {
		evs, err := sd.Feed(f[0], f[1])
		if err != nil {
			t.Fatalf("Feed(%s) error: %v", f[0], err)
		}
		all = append(all, evs...)
	}
	all = append(all, sd.Finish()...)
	return all, sd
}

// r305yaDeltaStop 取流里补发/携带的 EvMessageDelta 停因（终止帧）。
func r305yaDeltaStop(t *testing.T, all []ir.Event) ir.StopReason {
	t.Helper()
	for _, ev := range all {
		if ev.Type == ir.EvMessageDelta {
			return ev.StopReason
		}
	}
	t.Fatalf("no EvMessageDelta emitted: %+v", all)
	return ""
}

// r305yaChatWire 把同一组帧经 IR 转成 chat_completions 出站 SSE 全文。
func r305yaChatWire(t *testing.T, frames [][2]string) string {
	t.Helper()
	ic, ok := codec.Inbound(codec.ProtocolChatCompletions)
	if !ok {
		t.Fatal("chat inbound missing")
	}
	enc := ic.NewStreamEncoder(&ir.Request{Model: "claude-sonnet-4-6"})
	all, _ := r305yaFeed(t, frames)
	var sb strings.Builder
	for _, ev := range all {
		out, err := enc.Encode(ev)
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range out {
			sb.Write(b)
		}
	}
	for _, b := range enc.Finish() {
		sb.Write(b)
	}
	return sb.String()
}

// 控制组：完整客户端工具块（原名非空 + 合法 JSON 入参）省略 message_delta 时，
// message_stop 兜底推断 tool_use。修复前后都应 PASS（与 R58 / R8-12 一致）。
func TestR305YACompleteToolFallbackStillToolUse(t *testing.T) {
	frames := [][2]string{
		{"message_start", `{"type":"message_start","message":{"id":"msg_r305ya_ok","type":"message","role":"assistant","content":[],"model":"claude-sonnet-4-6","stop_reason":null,"usage":{"input_tokens":10,"output_tokens":1}}}`},
		{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_01WxYzAbCd","name":"get_weather","input":{}}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"city\":\"SH\"}"}}`},
		{"content_block_stop", `{"type":"content_block_stop","index":0}`},
		{"message_stop", `{"type":"message_stop"}`},
	}
	all, _ := r305yaFeed(t, frames)
	if got := r305yaDeltaStop(t, all); got != ir.StopToolUse {
		t.Fatalf("complete-tool fallback stop = %q, want tool_use", got)
	}
}

// 控制组：纯文本省略 message_delta 时兜底 end_turn。修复前后都应 PASS。
func TestR305YATextOnlyFallbackStillEndTurn(t *testing.T) {
	frames := [][2]string{
		{"message_start", `{"type":"message_start","message":{"id":"msg_r305ya_txt","type":"message","role":"assistant","content":[],"model":"claude-sonnet-4-6","usage":{"input_tokens":5,"output_tokens":1}}}`},
		{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hi"}}`},
		{"content_block_stop", `{"type":"content_block_stop","index":0}`},
		{"message_stop", `{"type":"message_stop"}`},
	}
	all, _ := r305yaFeed(t, frames)
	if got := r305yaDeltaStop(t, all); got != ir.StopEndTurn {
		t.Fatalf("text-only fallback stop = %q, want end_turn", got)
	}
}

// 缺陷组：tool_use 入参被截断成非法 JSON（上游 max_tokens 截断 / 中转丢帧），
// 且省略 message_delta。message_stop 兜底必须与 message_delta 路径及非流式
// DecodeResponseLossy 同判据（R8-12）：半截入参不算完整调用，停因留 end_turn，
// 不能谎报 tool_use。修复前 sawToolUse 见块即升格 → tool_use，本断言 FAIL。
func TestR305YATruncatedToolArgsFallbackNotPromoted(t *testing.T) {
	frames := [][2]string{
		{"message_start", `{"type":"message_start","message":{"id":"msg_r305ya_trunc","type":"message","role":"assistant","content":[],"model":"claude-sonnet-4-6","stop_reason":null,"usage":{"input_tokens":12,"output_tokens":64}}}`},
		{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_01TrUncAtEd","name":"get_weather","input":{}}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"city\":\"SH"}}`},
		{"content_block_stop", `{"type":"content_block_stop","index":0}`},
		{"message_stop", `{"type":"message_stop"}`},
	}
	all, _ := r305yaFeed(t, frames)
	if got := r305yaDeltaStop(t, all); got != ir.StopEndTurn {
		t.Fatalf("truncated-args fallback stop = %q, want end_turn (incomplete tool must not promote)", got)
	}
}

// 缺陷组：tool_use 缺 name（上游异常），省略 message_delta。非流式契约钉住
// 缺名不升格（nonstream_stop_align_test）。流式兜底必须同口径：留 end_turn。
// 修复前 sawToolUse=true → tool_use，本断言 FAIL。
func TestR305YANamelessToolFallbackNotPromoted(t *testing.T) {
	frames := [][2]string{
		{"message_start", `{"type":"message_start","message":{"id":"msg_r305ya_noname","type":"message","role":"assistant","content":[],"model":"claude-sonnet-4-6","stop_reason":null,"usage":{"input_tokens":8,"output_tokens":4}}}`},
		{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_01NaMeLeSs","name":"","input":{}}}`},
		{"content_block_stop", `{"type":"content_block_stop","index":0}`},
		{"message_stop", `{"type":"message_stop"}`},
	}
	all, _ := r305yaFeed(t, frames)
	if got := r305yaDeltaStop(t, all); got != ir.StopEndTurn {
		t.Fatalf("nameless-tool fallback stop = %q, want end_turn (nameless tool must not promote)", got)
	}
}

// 缺陷组（跨族后果）：截断入参的流转到 chat_completions 出站，修复前给
// finish_reason=tool_calls 配一段非法 JSON 入参，客户端照单执行即 JSON 解析
// 报错。修复后停因 end_turn → finish_reason=stop。本断言修复前 FAIL。
func TestR305YATruncatedToolCrossFamilyChatNotToolCalls(t *testing.T) {
	frames := [][2]string{
		{"message_start", `{"type":"message_start","message":{"id":"msg_r305ya_x","type":"message","role":"assistant","content":[],"model":"claude-sonnet-4-6","stop_reason":null,"usage":{"input_tokens":12,"output_tokens":64}}}`},
		{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_01TrUncAtEd","name":"get_weather","input":{}}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"city\":\"SH"}}`},
		{"content_block_stop", `{"type":"content_block_stop","index":0}`},
		{"message_stop", `{"type":"message_stop"}`},
	}
	out := r305yaChatWire(t, frames)
	if strings.Contains(out, `"finish_reason":"tool_calls"`) {
		t.Fatalf("truncated-args tool promoted to finish_reason=tool_calls cross-family:\n%s", out)
	}
	if !strings.Contains(out, `"finish_reason":"stop"`) {
		t.Fatalf("expected finish_reason=stop for incomplete tool, got:\n%s", out)
	}
}
