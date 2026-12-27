package gemini_test

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

var r265vbInterleavedFrames = []string{
	`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"callKx9mPq2Lw7R","name":"alpha","partialArgs":[{"jsonPath":"$.a","stringValue":"one","willContinue":true}],"willContinue":true}}]}}]}`,
	`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"callZy8nQr4Vt3U","name":"beta","partialArgs":[{"jsonPath":"$.b","stringValue":"x","willContinue":true}],"willContinue":true}}]}}]}`,
	`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"callKx9mPq2Lw7R","partialArgs":[{"jsonPath":"$.a","stringValue":"-more","willContinue":false}],"willContinue":false}}]}}]}`,
	`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"callZy8nQr4Vt3U","partialArgs":[{"jsonPath":"$.b","stringValue":"y","willContinue":false}],"willContinue":false}}]}}]}`,
	`{"candidates":[{"content":{"role":"model","parts":[{"text":""}]},"finishReason":"STOP"}]}`,
}

func r265vbRunGeminiStream(t *testing.T, frames []string) (*ir.Response, []ir.Event) {
	t.Helper()
	oc, ok := codec.Outbound("gemini")
	if !ok {
		t.Fatal("missing gemini outbound")
	}
	dec := oc.NewStreamDecoder()
	agg := &ir.Aggregator{}
	var all []ir.Event
	for i, f := range frames {
		evs, err := dec.Feed("", f)
		if err != nil {
			t.Fatalf("Feed frame %d: %v", i, err)
		}
		for _, ev := range evs {
			agg.Add(ev)
			all = append(all, ev)
		}
	}
	fin := dec.Finish()
	for _, ev := range fin {
		agg.Add(ev)
		all = append(all, ev)
	}
	return agg.Response(), all
}

func r265vbToolBlocks(t *testing.T, resp *ir.Response, wantCount int) []*ir.ToolUse {
	t.Helper()
	var out []*ir.ToolUse
	for _, b := range resp.Content {
		if b.Type == ir.BlockToolUse {
			if b.ToolUse == nil {
				t.Fatalf("tool block without ToolUse payload: %+v", b)
			}
			out = append(out, b.ToolUse)
		}
	}
	if len(out) != wantCount {
		t.Fatalf("expected %d tool blocks, got %d (content=%+v)", wantCount, len(out), resp.Content)
	}
	return out
}

func r265vbAssertToolInput(t *testing.T, tu *ir.ToolUse, wantName string, want map[string]any) {
	t.Helper()
	if tu.Name != wantName {
		t.Fatalf("tool name = %q, want %q", tu.Name, wantName)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(tu.Input), &got); err != nil {
		t.Fatalf("tool %s Input not valid JSON (%q): %v", tu.Name, tu.Input, err)
	}
	gb, _ := json.Marshal(got)
	wb, _ := json.Marshal(want)
	if string(gb) != string(wb) {
		t.Fatalf("tool %s Input = %s, want %s", tu.Name, gb, wb)
	}
}

func TestR265VBInterleavedParallelProgressiveToolArgsNotCrossed(t *testing.T) {
	resp, _ := r265vbRunGeminiStream(t, r265vbInterleavedFrames)
	tools := r265vbToolBlocks(t, resp, 2)
	if tools[0].ID == "" || tools[1].ID == "" || tools[0].ID == tools[1].ID {
		t.Fatalf("tool IDs not distinct and non-empty: %q vs %q", tools[0].ID, tools[1].ID)
	}
	r265vbAssertToolInput(t, tools[0], "alpha", map[string]any{"a": "one-more"})
	r265vbAssertToolInput(t, tools[1], "beta", map[string]any{"b": "xy"})

	// Cross-family non-stream encoding must also carry intact per-tool JSON args.
	chatIn, ok := codec.Inbound("chat_completions")
	if !ok {
		t.Fatal("missing chat_completions inbound")
	}
	chatBody, err := chatIn.EncodeResponse(resp)
	if err != nil {
		t.Fatalf("chat_completions EncodeResponse: %v", err)
	}
	var chatWire struct {
		Choices []struct {
			Message struct {
				ToolCalls []struct {
					ID       string `json:"id"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(chatBody, &chatWire); err != nil {
		t.Fatalf("chat response JSON: %v", err)
	}
	if len(chatWire.Choices) != 1 || len(chatWire.Choices[0].Message.ToolCalls) != 2 {
		t.Fatalf("chat tool_calls = %+v", chatWire)
	}
	tcs := chatWire.Choices[0].Message.ToolCalls
	var m1, m2 map[string]any
	if err := json.Unmarshal([]byte(tcs[0].Function.Arguments), &m1); err != nil {
		t.Fatalf("chat arguments[0] invalid JSON %q: %v", tcs[0].Function.Arguments, err)
	}
	if err := json.Unmarshal([]byte(tcs[1].Function.Arguments), &m2); err != nil {
		t.Fatalf("chat arguments[1] invalid JSON %q: %v", tcs[1].Function.Arguments, err)
	}
	if tcs[0].Function.Name != "alpha" || m1["a"] != "one-more" || len(m1) != 1 {
		t.Fatalf("chat tool[0] crossed: name=%s args=%v", tcs[0].Function.Name, m1)
	}
	if tcs[1].Function.Name != "beta" || m2["b"] != "xy" || len(m2) != 1 {
		t.Fatalf("chat tool[1] crossed: name=%s args=%v", tcs[1].Function.Name, m2)
	}
}

func TestR265VBPositiveControlSequentialProgressiveToolArgs(t *testing.T) {
	frames := []string{
		`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"callKx9mPq2Lw7R","name":"alpha","partialArgs":[{"jsonPath":"$.a","stringValue":"first","willContinue":true}],"willContinue":true}}]}}]}`,
		`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"callKx9mPq2Lw7R","partialArgs":[{"jsonPath":"$.a","stringValue":"-tail","willContinue":false}],"willContinue":false}}]}}]}`,
		`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"callZy8nQr4Vt3U","name":"beta","partialArgs":[{"jsonPath":"$.b","stringValue":"done","willContinue":false}],"willContinue":false}}]}}]}`,
		`{"candidates":[{"content":{"role":"model","parts":[{"text":""}]},"finishReason":"STOP"}]}`,
	}
	resp, _ := r265vbRunGeminiStream(t, frames)
	tools := r265vbToolBlocks(t, resp, 2)
	r265vbAssertToolInput(t, tools[0], "alpha", map[string]any{"a": "first-tail"})
	r265vbAssertToolInput(t, tools[1], "beta", map[string]any{"b": "done"})
}

func TestR265VBPositiveControlTerminalShellClosesSingleProgressive(t *testing.T) {
	frames := []string{
		`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"callKx9mPq2Lw7R","name":"alpha","partialArgs":[{"jsonPath":"$.a","stringValue":"solo","willContinue":true}],"willContinue":true}}]}}]}`,
		`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"callKx9mPq2Lw7R","willContinue":false}}]}}]}`,
		`{"candidates":[{"content":{"role":"model","parts":[{"text":""}]},"finishReason":"STOP"}]}`,
	}
	resp, _ := r265vbRunGeminiStream(t, frames)
	tools := r265vbToolBlocks(t, resp, 1)
	r265vbAssertToolInput(t, tools[0], "alpha", map[string]any{"a": "solo"})
}
