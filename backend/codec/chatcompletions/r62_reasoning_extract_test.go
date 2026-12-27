package chatcompletions_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func chatNonStreamLossy(t *testing.T, body string) (*ir.Response, []string) {
	t.Helper()
	oc, _ := codec.Outbound(codec.ProtocolChatCompletions)
	lr, ok := oc.(codec.LossyResponseDecoder)
	if !ok {
		t.Fatal("chat outbound missing LossyResponseDecoder")
	}
	resp, notes, err := lr.DecodeResponseLossy([]byte(body))
	if err != nil {
		t.Fatalf("DecodeResponseLossy failed: %v", err)
	}
	return resp, notes
}

func joinThinking(resp *ir.Response) string {
	var sb strings.Builder
	for _, b := range resp.Content {
		if b.Type == ir.BlockThinking && b.Thinking != nil {
			sb.WriteString(b.Thinking.Text)
		}
	}
	return sb.String()
}

func TestR62ReasoningContentArrayAndObjectDoNotBreakDecode(t *testing.T) {
	// 数组形态：此前 string 类型字段直接 Unmarshal 报错整份响应失败。
	resp, _ := chatNonStreamLossy(t, `{"id":"c1","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","reasoning_content":[{"text":"part1"},{"text":"part2"}],"content":"ans"}}]}`)
	if got := joinThinking(resp); got != "part1part2" {
		t.Fatalf("array reasoning_content extracted = %q, want part1part2", got)
	}
	// 对象形态。
	resp2, _ := chatNonStreamLossy(t, `{"id":"c1","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","reasoning_content":{"reasoning":"obj-think"},"content":"ans"}}]}`)
	if got := joinThinking(resp2); got != "obj-think" {
		t.Fatalf("object reasoning_content extracted = %q, want obj-think", got)
	}
}

func TestR62ReasoningAndReasoningDetailsFallback(t *testing.T) {
	// reasoning 字符串回退。
	resp, _ := chatNonStreamLossy(t, `{"id":"c1","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","reasoning":"plain-reasoning","content":"ans"}}]}`)
	if got := joinThinking(resp); got != "plain-reasoning" {
		t.Fatalf("reasoning string = %q", got)
	}

	// reasoning_details：text 与 summary 均收，encrypted data 密文绝不混入正文。
	rd := `{"type":"reasoning.text","text":"rd1 "},{"type":"reasoning.text","text":"rd2"},` +
		`{"type":"reasoning.summary","summary":" SUM"},{"type":"reasoning.encrypted","data":"CIPHERTEXT_SECRET"}`
	resp2, _ := chatNonStreamLossy(t, `{"id":"c1","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","reasoning_details":[`+rd+`],"content":"ans"}}]}`)
	got := joinThinking(resp2)
	if got != "rd1 rd2 SUM" {
		t.Fatalf("reasoning_details extracted = %q, want %q", got, "rd1 rd2 SUM")
	}
	if strings.Contains(got, "CIPHERTEXT") {
		t.Fatalf("encrypted data leaked into thinking text: %q", got)
	}
}

func TestR62ReasoningPriorityAndAltDropNote(t *testing.T) {
	// 优先级 reasoning_content > reasoning > reasoning_details；异文次要字段须报丢弃。
	resp, notes := chatNonStreamLossy(t, `{"id":"c1","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","reasoning_content":"winner","reasoning":"winner plus extra tail","reasoning_details":[{"text":"third"}],"content":"ans"}}]}`)
	if got := joinThinking(resp); got != "winner" {
		t.Fatalf("priority winner = %q, want winner", got)
	}
	found := false
	for _, n := range notes {
		if strings.Contains(n, "alternate reasoning field") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected alternate reasoning drop note, got %v", notes)
	}

	// 同文回显（常见网关双写 reasoning 与 reasoning_content）不报丢失。
	_, notesDup := chatNonStreamLossy(t, `{"id":"c1","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","reasoning_content":"same thought","reasoning":"same thought","content":"ans"}}]}`)
	for _, n := range notesDup {
		if strings.Contains(n, "alternate reasoning field") {
			t.Fatalf("false positive alt-reasoning note for identical echo: %v", notesDup)
		}
	}
}

func TestR62StreamReasoningFlexibleAndRequestHistory(t *testing.T) {
	oc, _ := codec.Outbound(codec.ProtocolChatCompletions)
	sd := oc.NewStreamDecoder()
	frames := []string{
		`{"id":"c1","choices":[{"index":0,"delta":{"role":"assistant"}}]}`,
		`{"id":"c1","choices":[{"index":0,"delta":{"reasoning":{"text":"stream-obj-think"}}}]}`,
		`{"id":"c1","choices":[{"index":0,"delta":{"reasoning_details":[{"type":"reasoning.text","text":" +rd"}]}}]}`,
		`{"id":"c1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		`[DONE]`,
	}
	var think string
	for _, f := range frames {
		evs, err := sd.Feed("", f)
		if err != nil {
			t.Fatalf("Feed failed on flexible reasoning frame: %v (%s)", err, f)
		}
		for _, ev := range evs {
			if ev.Type == ir.EvThinkingDelta {
				think += ev.Text
			}
		}
	}
	if think != "stream-obj-think +rd" {
		t.Fatalf("stream flexible reasoning = %q", think)
	}

	// 请求历史 assistant 携带 reasoning（非 reasoning_content）也应恢复成 thinking 块。
	ic, _ := codec.Inbound(codec.ProtocolChatCompletions)
	req, err := ic.DecodeRequest([]byte(`{"model":"gpt-4o","messages":[{"role":"user","content":"q"},{"role":"assistant","content":"a","reasoning_details":[{"type":"reasoning.text","text":"hist-think"}]}]}`))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	hasThink := false
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.Type == ir.BlockThinking && b.Thinking != nil && b.Thinking.Text == "hist-think" {
				hasThink = true
			}
		}
	}
	if !hasThink {
		t.Fatalf("request assistant reasoning_details not decoded into thinking: %+v", req.Messages)
	}
}
