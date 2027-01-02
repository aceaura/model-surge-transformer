package codec_test

// Placement: backend/codec/anthropic_inference_speed_test.go
// Package: codec_test
//
// anthropic 响应侧 usage 是判别式回执载体。官方 beta Usage 在 service_tier /
// inference_geo 之外还携带 speed（anthropic/types/beta/beta_usage.py:60，
// Optional[Literal["standard","fast"]]，"The inference speed mode used for this
// request"，fast-mode-2026-02-01 beta）：上游对本轮**实际**推理速度档位的回执。
// 请求侧偏好已有 ir.Request.Speed 槽位，但响应侧回执 IR 没有槽位（ir.Usage 无
// speed 维）。基线 wireUsage 未建模该键→json.Unmarshal 静默吞掉、零注记：客户端
// 点了 fast 却无从确认上游究竟按 fast 还是 standard 跑的，速度档位这一性能/计费
// 归因维度整段蒸发，与同结构 service_tier/inference_geo 都已建模带回的纪律不一致。
//
// 以下钉住 note-only 加性修复：非空 speed 经独立构造器 InferenceSpeedDropNote 报出
// （流式按响应级跨帧去重记首次档位，非流式同判据规则 b），正文与停因照常不受影响；
// 空串/null/缺省/非字符串空壳不算真载荷（规则 a），且非字符串畸形值不新增拒绝路径；
// 无 speed 的正常响应不误报。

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
	v3SpeedMarker   = "dropped the upstream inference speed echo"
	v3SpeedFastSub  = "usage.speed=fast"
	v3SpeedStdSub   = "usage.speed=standard"
	v3SpeedFastBody = `{"id":"msg_01V3Speed","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[{"type":"text","text":"Hello"}],"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":5,"speed":"fast"}}`
	v3SpeedStdBody  = `{"id":"msg_01V3Speed","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[{"type":"text","text":"Hello"}],"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":5,"speed":"standard"}}`
	v3SpeedEmpty    = `{"id":"msg_01V3Speed","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[{"type":"text","text":"Hello"}],"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":5,"speed":""}}`
	v3SpeedNull     = `{"id":"msg_01V3Speed","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[{"type":"text","text":"Hello"}],"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":5,"speed":null}}`
	v3SpeedAbsent   = `{"id":"msg_01V3Speed","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[{"type":"text","text":"Hello"}],"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":5}}`
	// 非字符串畸形值：探针槽用 RawMessage 收，不得让整份 usage 解析失败（不新增拒绝路径）。
	v3SpeedNumber = `{"id":"msg_01V3Speed","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[{"type":"text","text":"Hello"}],"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":5,"speed":123}}`
	v3SpeedStart  = `{"type":"message_start","message":{"id":"msg_01V3Speed","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":0,"speed":"fast"}}}`
	v3SpeedDelta  = `{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":5}}`
	v3SpeedStop   = `{"type":"message_stop"}`
)

func v3SpeedHasNote(notes []string, sub string) bool {
	for _, n := range notes {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

func v3SpeedNonStream(t *testing.T, body string) (*ir.Response, []string) {
	t.Helper()
	oc, ok := codec.Outbound("anthropic")
	if !ok {
		t.Fatal("anthropic outbound missing")
	}
	ld, ok := oc.(codec.LossyResponseDecoder)
	if !ok {
		t.Fatal("anthropic outbound does not implement LossyResponseDecoder")
	}
	resp, notes, err := ld.DecodeResponseLossy([]byte(body))
	if err != nil {
		t.Fatalf("anthropic DecodeResponseLossy: %v", err)
	}
	return resp, notes
}

func v3SpeedStreamNotes(t *testing.T, frames ...[2]string) []string {
	t.Helper()
	oc, ok := codec.Outbound("anthropic")
	if !ok {
		t.Fatal("anthropic outbound missing")
	}
	dec := oc.NewStreamDecoder()
	for _, f := range frames {
		if _, err := dec.Feed(f[0], f[1]); err != nil {
			t.Fatalf("anthropic stream Feed %q: %v", f[0], err)
		}
	}
	dec.Finish()
	sn, ok := dec.(codec.StreamNotes)
	if !ok {
		t.Fatal("anthropic stream decoder does not implement StreamNotes")
	}
	return sn.Notes()
}

// TestR515V3AnthropicInferenceSpeedNonStream 非流式：真载荷 speed 必须经独立注记报出。
func TestR515V3AnthropicInferenceSpeedNonStream(t *testing.T) {
	for _, tc := range []struct {
		name, body, sub string
	}{
		{"fast", v3SpeedFastBody, v3SpeedFastSub},
		{"standard", v3SpeedStdBody, v3SpeedStdSub},
	} {
		resp, notes := v3SpeedNonStream(t, tc.body)
		if !v3SpeedHasNote(notes, v3SpeedMarker) || !v3SpeedHasNote(notes, tc.sub) {
			t.Fatalf("%s: inference speed note missing, notes=%v", tc.name, notes)
		}
		if resp.StopReason != ir.StopEndTurn {
			t.Fatalf("%s: stop reason changed to %q", tc.name, resp.StopReason)
		}
		if len(resp.Content) != 1 || resp.Content[0].Text != "Hello" {
			t.Fatalf("%s: content changed: %+v", tc.name, resp.Content)
		}
	}
}

// TestR515V3AnthropicInferenceSpeedStream 流式：message_start 携带 speed 同样报出（规则 b）。
func TestR515V3AnthropicInferenceSpeedStream(t *testing.T) {
	notes := v3SpeedStreamNotes(t,
		[2]string{"message_start", v3SpeedStart},
		[2]string{"message_delta", v3SpeedDelta},
		[2]string{"message_stop", v3SpeedStop},
	)
	if !v3SpeedHasNote(notes, v3SpeedMarker) || !v3SpeedHasNote(notes, v3SpeedFastSub) {
		t.Fatalf("stream inference speed note missing, notes=%v", notes)
	}
}

// TestR515V3AnthropicInferenceSpeedShells 空壳（空串/null/缺省/非字符串）不计（规则 a）。
func TestR515V3AnthropicInferenceSpeedShells(t *testing.T) {
	for _, body := range []string{v3SpeedEmpty, v3SpeedNull, v3SpeedAbsent, v3SpeedNumber} {
		resp, notes := v3SpeedNonStream(t, body)
		if v3SpeedHasNote(notes, v3SpeedMarker) {
			t.Fatalf("empty shell reported: notes=%v body=%s", notes, body)
		}
		if resp.StopReason != ir.StopEndTurn {
			t.Fatalf("shell stop reason changed: %q", resp.StopReason)
		}
	}
}

// TestR515V3AnthropicInferenceSpeedDedup 流式跨帧去重：speed 只随完整 Usage 抵达，
// 多帧重复携带同一档位只报一次。
func TestR515V3AnthropicInferenceSpeedDedup(t *testing.T) {
	notes := v3SpeedStreamNotes(t,
		[2]string{"message_start", v3SpeedStart},
		[2]string{"message_delta", v3SpeedDelta},
		[2]string{"message_stop", v3SpeedStop},
	)
	n := 0
	for _, note := range notes {
		if strings.Contains(note, v3SpeedMarker) {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("inference speed note count = %d, want 1 (cross-frame dedup), notes=%v", n, notes)
	}
}
