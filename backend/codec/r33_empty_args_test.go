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

func r33Bridge(t *testing.T, up, client, raw string) string {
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
	return buf.String()
}

func r33ChatConcatArgs(t *testing.T, sse string) string {
	t.Helper()
	var args strings.Builder
	for _, line := range strings.Split(sse, "\n") {
		if !strings.HasPrefix(line, "data: ") || line == "data: [DONE]" {
			continue
		}
		var m struct {
			Choices []struct {
				Delta struct {
					ToolCalls []struct {
						Function struct {
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &m); err != nil {
			continue
		}
		for _, c := range m.Choices {
			for _, tc := range c.Delta.ToolCalls {
				args.WriteString(tc.Function.Arguments)
			}
		}
	}
	return args.String()
}

func TestR33EmptyArgsDecodeToCleanClientJSON(t *testing.T) {
	anthSSE := func(extraDelta string) string {
		return "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"c\",\"content\":[],\"usage\":{\"input_tokens\":5,\"output_tokens\":1}}}\n\n" +
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"toolu_1\",\"name\":\"now\",\"input\":{}}}\n\n" +
			extraDelta +
			"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\"},\"usage\":{\"output_tokens\":4}}\n\n" +
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
	}
	emptyDelta := "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"\"}}\n\n"
	realDelta := "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"a\\\":1}\"}}\n\n"

	// 1. Anthropic 官方常见的空 partial_json 后无参数：到 Chat 必须得到 "{}", 到 Anthropic 也必须得到 "{}"。
	outChat := r33Bridge(t, "anthropic", "chat_completions", anthSSE(emptyDelta))
	if got := r33ChatConcatArgs(t, outChat); got != "{}" {
		t.Errorf("anthropic empty partial_json -> chat args = %q, want {}", got)
	}
	outAnth := r33Bridge(t, "anthropic", "anthropic", anthSSE(emptyDelta))
	if !strings.Contains(outAnth, `"partial_json":"{}"`) {
		t.Errorf("anthropic empty partial_json -> anthropic 关块应补 {}: %s", outAnth)
	}

	// 2. 空增量后有真实增量：绝不重复补 "{}" 污染前缀。
	outReal := r33Bridge(t, "anthropic", "chat_completions", anthSSE(emptyDelta+realDelta))
	if got := r33ChatConcatArgs(t, outReal); got != `{"a":1}` {
		t.Errorf("empty + real delta concat = %q, want {\"a\":1}", got)
	}

	// 3. Gemini functionCall 无 args：流式到 Chat 得 "{}"，非流式重编也得 "{}"。
	gemSSE := "data: {\"candidates\":[{\"index\":0,\"content\":{\"role\":\"model\",\"parts\":[{\"functionCall\":{\"name\":\"now\"}}]},\"finishReason\":\"STOP\"}]}\n\n"
	if got := r33ChatConcatArgs(t, r33Bridge(t, "gemini", "chat_completions", gemSSE)); got != "{}" {
		t.Errorf("gemini no-args functionCall stream -> chat args = %q, want {}", got)
	}
	ocGem, _ := codec.Outbound("gemini")
	icChat, _ := codec.Inbound("chat_completions")
	gr, err := ocGem.DecodeResponse([]byte(`{"candidates":[{"index":0,"content":{"parts":[{"functionCall":{"name":"now"}}]},"finishReason":"STOP"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	gb, err := icChat.EncodeResponse(gr)
	if err != nil || !strings.Contains(string(gb), `"arguments":"{}"`) {
		t.Errorf("gemini no-args non-stream -> chat = %s err=%v", gb, err)
	}

	// 4. Responses 空 delta + close：done 与 output_item.done 的 arguments 均为 "{}"。
	respSSE := "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"r1\",\"object\":\"response\",\"created_at\":1,\"model\":\"gpt\",\"status\":\"in_progress\",\"output\":[],\"parallel_tool_calls\":true,\"tool_choice\":\"auto\",\"tools\":[]}}\n\n" +
		"event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"type\":\"function_call\",\"id\":\"fc_1\",\"call_id\":\"call_1\",\"name\":\"now\",\"arguments\":\"\",\"status\":\"in_progress\"}}\n\n" +
		"event: response.function_call_arguments.delta\ndata: {\"type\":\"response.function_call_arguments.delta\",\"output_index\":0,\"item_id\":\"fc_1\",\"delta\":\"\"}\n\n" +
		"event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"type\":\"function_call\",\"id\":\"fc_1\",\"call_id\":\"call_1\",\"name\":\"now\",\"arguments\":\"\",\"status\":\"completed\"}}\n\n" +
		"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"r1\",\"object\":\"response\",\"created_at\":1,\"model\":\"gpt\",\"status\":\"completed\",\"output\":[],\"parallel_tool_calls\":true,\"tool_choice\":\"auto\",\"tools\":[]}}\n\n"
	rOut := r33Bridge(t, "responses", "responses", respSSE)
	icResp, _ := codec.Inbound("responses")
	_ = icResp
	for _, line := range strings.Split(rOut, "\n") {
		if strings.Contains(line, `"function_call_arguments.done"`) || strings.Contains(line, `"response.output_item.done"`) {
			if !strings.Contains(line, `"arguments":"{}"`) {
				t.Errorf("responses done 帧应为 {} 参数: %s", line)
			}
		}
	}
}

func TestR33NonStreamAndDirectStreamBlankArgs(t *testing.T) {
	// NormalizeToolInput 纯空白视为无参。
	if b, ok := ir.NormalizeToolInput([]byte("  \n ")); !ok || string(b) != "{}" {
		t.Fatalf("NormalizeToolInput(whitespace) = %s, %v", b, ok)
	}
	// 畸形非空原文不被清空成 {}。
	icChat, _ := codec.Inbound("chat_completions")
	icResp, _ := codec.Inbound("responses")
	for _, tc := range []struct {
		in   string
		want string
	}{{"", "{}"}, {"   ", "{}"}, {`{"x":1}`, `{"x":1}`}, {`{"bad":`, `{"bad":`}} {
		r := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopToolUse, Content: []ir.Block{{
			Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "c1", Name: "f", Input: tc.in},
		}}}
		cb, err := icChat.EncodeResponse(r)
		if err != nil {
			t.Fatal(err)
		}
		var cm struct {
			Choices []struct {
				Message struct {
					ToolCalls []struct {
						Function struct {
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"message"`
			} `json:"choices"`
		}
		_ = json.Unmarshal(cb, &cm)
		if got := cm.Choices[0].Message.ToolCalls[0].Function.Arguments; got != tc.want {
			t.Errorf("chat non-stream input=%q args=%q, want %q", tc.in, got, tc.want)
		}
		rb, err := icResp.EncodeResponse(r)
		if err != nil {
			t.Fatal(err)
		}
		var rm struct {
			Output []struct {
				Arguments string `json:"arguments"`
			} `json:"output"`
		}
		_ = json.Unmarshal(rb, &rm)
		if len(rm.Output) == 0 || rm.Output[0].Arguments != tc.want {
			t.Errorf("responses non-stream input=%q out=%s, want arguments=%q", tc.in, rb, tc.want)
		}
	}

	// 直接给 Chat 编码器发空 EvToolInput：关块仍补 "{}"。
	ic, _ := codec.Inbound("chat_completions")
	enc := ic.NewStreamEncoder(&ir.Request{Model: "m"})
	var buf bytes.Buffer
	for _, ev := range []ir.Event{
		{Type: ir.EvMessageStart},
		{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "c1", Name: "now"}}},
		{Type: ir.EvToolInput, Index: 0, Text: ""},
		{Type: ir.EvToolInput, Index: 0, Text: "  "},
		{Type: ir.EvBlockStop, Index: 0},
		{Type: ir.EvMessageDelta, StopReason: ir.StopToolUse},
		{Type: ir.EvMessageStop},
	} {
		bs, err := enc.Encode(ev)
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range bs {
			buf.Write(b)
		}
	}
	for _, b := range enc.Finish() {
		buf.Write(b)
	}
	if got := r33ChatConcatArgs(t, buf.String()); got != "{}" {
		t.Errorf("direct blank EvToolInput -> chat concat = %q, want {}", got)
	}

	// IncompleteTools 不把纯空白当残缺入参。
	var agg ir.Aggregator
	agg.Add(ir.Event{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "c1", Name: "now"}}})
	agg.Add(ir.Event{Type: ir.EvToolInput, Index: 0, Text: "  "})
	if got := agg.IncompleteTools(); len(got) != 0 {
		t.Errorf("IncompleteTools whitespace-only = %v, want none", got)
	}
}
