package anthropic_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestAnthropicNonStreamToolStopPromotionAndLossyNotes(t *testing.T) {
	oc, ok := codec.Outbound("anthropic")
	if !ok {
		t.Fatal("anthropic outbound missing")
	}

	for _, sr := range []string{`"end_turn"`, `null`, `""`} {
		body := []byte(`{"id":"msg_1","type":"message","role":"assistant","model":"claude-test","content":[{"type":"tool_use","id":"toolu_9","name":"get_weather","input":{"city":"Paris"}}],"stop_reason":` + sr + `,"usage":{"input_tokens":10,"output_tokens":5}}`)
		r, err := oc.DecodeResponse(body)
		if err != nil {
			t.Fatal(err)
		}
		if r.StopReason != ir.StopToolUse {
			t.Errorf("stop_reason=%s decoded StopReason=%q, want tool_use", sr, r.StopReason)
		}
		// Anthropic 同族非流式编码
		icA, _ := codec.Inbound("anthropic")
		ab, err := icA.EncodeResponse(r)
		if err != nil {
			t.Fatal(err)
		}
		var am map[string]any
		json.Unmarshal(ab, &am)
		if am["stop_reason"] != "tool_use" {
			t.Errorf("Anthropic re-encode stop_reason=%v, want tool_use", am["stop_reason"])
		}
		// Chat 非流式编码
		icC, _ := codec.Inbound("chat_completions")
		cb, err := icC.EncodeResponse(r)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(cb), `"finish_reason":"tool_calls"`) {
			t.Errorf("Chat encode finish_reason not tool_calls: %s", string(cb))
		}
	}

	// 半截非 JSON 参数不升格为 tool_use
	// input 必须是合法 JSON 才能放进非流式响应体；若上游真发了非法 input 字符串整体 JSON 都非法。
	// 用 input 为 null / 字符串形态检查名称缺失保护：name 为空不升格。
	noName := []byte(`{"id":"msg_nn","type":"message","role":"assistant","model":"claude-test","content":[{"type":"tool_use","id":"toolu_1","name":"","input":{}}],"stop_reason":"end_turn"}`)
	if r, err := oc.DecodeResponse(noName); err != nil {
		t.Fatal(err)
	} else if r.StopReason != ir.StopEndTurn {
		t.Errorf("nameless tool_use promoted to %q, want end_turn", r.StopReason)
	}

	// 纯文本 end_turn / max_tokens / refusal 不升格且标准枚举无注记
	ld, ok := oc.(codec.LossyResponseDecoder)
	if !ok {
		t.Fatal("anthropic outbound does not implement codec.LossyResponseDecoder")
	}
	for _, sr := range []string{"end_turn", "max_tokens", "refusal", "pause_turn"} {
		body := []byte(`{"id":"m","type":"message","role":"assistant","model":"c","content":[{"type":"text","text":"ok"}],"stop_reason":"` + sr + `","usage":{"input_tokens":1,"output_tokens":1}}`)
		r, notes, err := ld.DecodeResponseLossy(body)
		if err != nil || len(notes) != 0 || r.StopReason == ir.StopToolUse {
			t.Errorf("standard stop_reason %s: stop=%q notes=%v err=%v", sr, r.StopReason, notes, err)
		}
		plain, err := oc.DecodeResponse(body)
		if err != nil || !reflect.DeepEqual(r, plain) {
			t.Errorf("DecodeResponse vs DecodeResponseLossy mismatch for %s", sr)
		}
	}

	// 非安全异常停因：保留 end_turn 映射且注记回带原值；两路径响应一致
	for _, sr := range []string{"schema_enforcement_failed", "weird_future_stop"} {
		body := []byte(`{"id":"m","type":"message","role":"assistant","model":"c","content":[{"type":"text","text":"ok"}],"stop_reason":"` + sr + `","usage":{"input_tokens":1,"output_tokens":1}}`)
		r, notes, err := ld.DecodeResponseLossy(body)
		if err != nil || r.StopReason != ir.StopEndTurn {
			t.Fatalf("%s: stop=%q err=%v", sr, r.StopReason, err)
		}
		joined := strings.Join(notes, "\n")
		if !strings.Contains(joined, sr) {
			t.Errorf("expected lossy note containing %s, got %v", sr, notes)
		}
		plain, _ := oc.DecodeResponse(body)
		if !reflect.DeepEqual(r, plain) {
			t.Errorf("plain and lossy DecodeResponse differ for %s", sr)
		}
	}
}
