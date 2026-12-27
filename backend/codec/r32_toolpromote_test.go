package codec_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/bridge"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r32BridgeSSE(t *testing.T, up, client, raw string) (string, ir.TerminalInfo) {
	t.Helper()
	upOC, _ := codec.Outbound(up)
	clIC, _ := codec.Inbound(client)
	s := bridge.New(upOC.NewStreamDecoder(), clIC.NewStreamEncoder(&ir.Request{Model: "m"}))
	var buf bytes.Buffer
	sc := codec.NewFrameScanner(bytes.NewReader([]byte(raw)))
	for sc.Scan() {
		f := sc.Frame()
		fs, err := s.Feed(f.Event, f.Data)
		if err != nil {
			t.Fatalf("bridge feed: %v", err)
		}
		for _, b := range fs {
			buf.Write(b)
		}
	}
	for _, b := range s.Finish() {
		buf.Write(b)
	}
	return buf.String(), s.TerminalInfo()
}

func r32BridgeAgg(t *testing.T, up, raw string) *ir.Response {
	t.Helper()
	upOC, _ := codec.Outbound(up)
	dec := upOC.NewStreamDecoder()
	agg := &bridge.Aggregate{}
	sc := codec.NewFrameScanner(bytes.NewReader([]byte(raw)))
	for sc.Scan() {
		f := sc.Frame()
		evs, err := dec.Feed(f.Event, f.Data)
		if err != nil {
			t.Fatalf("decode feed: %v", err)
		}
		agg.AddAll(evs)
	}
	agg.AddAll(dec.Finish())
	return agg.Response()
}

func TestR32ToolUsePromotionUnified(t *testing.T) {
	ocChat, _ := codec.Outbound("chat_completions")
	ocGem, _ := codec.Outbound("gemini")
	icChat, _ := codec.Inbound("chat_completions")

	// 1. Chat 非流式：finish_reason:"stop" + 完整 tool_calls → tool_use。
	chatStopTool := `{"id":"c1","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,` +
		`"message":{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"f","arguments":"{\"x\":1}"}}]},` +
		`"finish_reason":"stop"}]}`
	r, err := ocChat.DecodeResponse([]byte(chatStopTool))
	if err != nil || r.StopReason != ir.StopToolUse {
		t.Fatalf("Chat NS stop+tool_calls IR stop = %q err=%v, want tool_use", r.StopReason, err)
	}
	enc, _ := icChat.EncodeResponse(r)
	if !strings.Contains(string(enc), `"finish_reason":"tool_calls"`) {
		t.Errorf("Chat NS 重编码 finish_reason 应为 tool_calls: %s", enc)
	}

	// 2. Chat 非流式：length + tool_calls 不升格。
	chatLenTool := strings.Replace(chatStopTool, `"finish_reason":"stop"`, `"finish_reason":"length"`, 1)
	rl, err := ocChat.DecodeResponse([]byte(chatLenTool))
	if err != nil || rl.StopReason != ir.StopMaxTokens {
		t.Fatalf("Chat NS length+tool_calls IR stop = %q, want max_tokens", rl.StopReason)
	}

	// 3. Chat 流式：delta.tool_calls + finish_reason:"stop" → 终态 tool_use，出站 tool_calls。
	chatSSEStop := "data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"f\",\"arguments\":\"\"}}]}}]}\n\n" +
		"data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"{\\\"x\\\":1}\"}}]}}]}\n\n" +
		"data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
		"data: [DONE]\n\n"
	outSSE, ti := r32BridgeSSE(t, "chat_completions", "chat_completions", chatSSEStop)
	if ti.StopReason != ir.StopToolUse || !strings.Contains(outSSE, `"finish_reason":"tool_calls"`) {
		t.Errorf("Chat stream stop+tool_calls 终态=%q SSE=%s", ti.StopReason, outSSE)
	}

	// 4. Chat 流式：length 不升格；残缺 JSON 入参不升格。
	chatSSELen := strings.Replace(chatSSEStop, `"finish_reason":"stop"`, `"finish_reason":"length"`, 1)
	outLen, tiLen := r32BridgeSSE(t, "chat_completions", "chat_completions", chatSSELen)
	if tiLen.StopReason != ir.StopMaxTokens || !strings.Contains(outLen, `"finish_reason":"length"`) {
		t.Errorf("Chat stream length+tool_calls 应保留 length: ti=%+v SSE=%s", tiLen, outLen)
	}
	chatSSEBadJSON := strings.Replace(chatSSEStop, `{\"x\":1}`, `{\"x\":`, 1)
	_, tiBad := r32BridgeSSE(t, "chat_completions", "chat_completions", chatSSEBadJSON)
	if tiBad.StopReason != ir.StopEndTurn {
		t.Errorf("Chat 残缺参数工具块不应升格 tool_use，实得 %q", tiBad.StopReason)
	}

	// 5. Gemini 流式与非流式一致：functionCall + MAX_TOKENS 均保留截断不升格；STOP 均升 tool_use。
	gemMaxNS := `{"candidates":[{"index":0,"content":{"parts":[{"functionCall":{"name":"f","args":{"x":1}}}]},` +
		`"finishReason":"MAX_TOKENS"}]}`
	gr, err := ocGem.DecodeResponse([]byte(gemMaxNS))
	if err != nil || gr.StopReason != ir.StopMaxTokens {
		t.Fatalf("Gemini NS functionCall+MAX_TOKENS stop = %q want max_tokens err=%v", gr.StopReason, err)
	}
	gemMaxSSE := "data: " + gemMaxNS + "\n\n"
	_, tiGMax := r32BridgeSSE(t, "gemini", "chat_completions", gemMaxSSE)
	if tiGMax.StopReason != ir.StopMaxTokens {
		t.Errorf("Gemini stream MAX_TOKENS+tool 终态 = %q, want max_tokens", tiGMax.StopReason)
	}
	aggG := r32BridgeAgg(t, "gemini", gemMaxSSE)
	if aggG.StopReason != ir.StopMaxTokens {
		t.Errorf("Aggregator 重建 Gemini MAX_TOKENS+tool stop = %q, want max_tokens", aggG.StopReason)
	}

	// 6. Gemini finishReason 先到、functionCall 后到（跨帧先后颠倒）：Finish 结算仍升 tool_use。
	gemOrderSSE := "data: {\"candidates\":[{\"index\":0,\"finishReason\":\"STOP\"}]}\n\n" +
		"data: {\"candidates\":[{\"index\":0,\"content\":{\"parts\":[{\"functionCall\":{\"name\":\"f\",\"args\":{}}}]}}]}\n\n"
	outGemOrder, tiGemOrder := r32BridgeSSE(t, "gemini", "chat_completions", gemOrderSSE)
	if tiGemOrder.StopReason != ir.StopToolUse || !strings.Contains(outGemOrder, `"finish_reason":"tool_calls"`) {
		t.Errorf("finishReason 先到时 Finish 仍应结算为 tool_use: %q %s", tiGemOrder.StopReason, outGemOrder)
	}
}

func TestR32GeminiEncodeTruncationNotStop(t *testing.T) {
	icGem, _ := codec.Inbound("gemini")
	for _, sr := range []ir.StopReason{ir.StopContextWindow, ir.StopMaxMessages, ir.StopSteered, ir.StopPauseTurn, ir.StopIncomplete, ir.StopMaxTokens} {
		r := &ir.Response{ID: "g1", Model: "m", Content: []ir.Block{{Type: ir.BlockText, Text: "partial"}}, StopReason: sr}
		b, err := icGem.EncodeResponse(r)
		if err != nil {
			t.Fatal(err)
		}
		var m struct {
			Candidates []struct {
				FinishReason string `json:"finishReason"`
			} `json:"candidates"`
		}
		_ = json.Unmarshal(b, &m)
		if m.Candidates[0].FinishReason != "MAX_TOKENS" {
			t.Errorf("Gemini encode %s finishReason = %q, want MAX_TOKENS", sr, m.Candidates[0].FinishReason)
		}
	}
}
