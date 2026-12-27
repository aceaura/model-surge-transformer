package responses_test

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

func TestResponsesIncompleteStatusWithoutReasonBeatsToolCall(t *testing.T) {
	oc, ok := codec.Outbound("responses")
	if !ok {
		t.Fatal("no responses outbound")
	}
	chatIn, _ := codec.Inbound("chat_completions")
	anthIn, _ := codec.Inbound("anthropic")

	bodies := map[string]string{
		"details_null":   `{"id":"r_inc","object":"response","status":"incomplete","incomplete_details":null,"model":"gpt-test","output":[{"type":"function_call","id":"fc1","call_id":"c1","name":"f","arguments":"{\"a\":"}]}`,
		"details_omitted": `{"id":"r_inc","object":"response","status":"incomplete","model":"gpt-test","output":[{"type":"function_call","id":"fc1","call_id":"c1","name":"f","arguments":"{}"}]}`,
		"custom_tool":    `{"id":"r_inc","object":"response","status":"incomplete","model":"gpt-test","output":[{"type":"custom_tool_call","call_id":"c1","name":"f","input":"{}"}]}`,
	}
	for tag, body := range bodies {
		r, err := oc.DecodeResponse([]byte(body))
		if err != nil {
			t.Fatalf("%s decode: %v", tag, err)
		}
		if r.StopReason != ir.StopMaxTokens {
			t.Errorf("%s non-stream StopReason=%q, want max_tokens", tag, r.StopReason)
		}
		cb, err := chatIn.EncodeResponse(r)
		if err != nil {
			t.Fatalf("%s chat encode: %v", tag, err)
		}
		var cc struct {
			Choices []struct {
				FinishReason string `json:"finish_reason"`
			} `json:"choices"`
		}
		if err := json.Unmarshal(cb, &cc); err != nil || len(cc.Choices) != 1 {
			t.Fatalf("%s chat body: %s err=%v", tag, cb, err)
		}
		if cc.Choices[0].FinishReason != "length" {
			t.Errorf("%s chat finish_reason=%q, want length", tag, cc.Choices[0].FinishReason)
		}
		ab, err := anthIn.EncodeResponse(r)
		if err != nil {
			t.Fatalf("%s anth encode: %v", tag, err)
		}
		var am struct {
			StopReason string `json:"stop_reason"`
		}
		if err := json.Unmarshal(ab, &am); err != nil {
			t.Fatal(err)
		}
		if am.StopReason != "max_tokens" {
			t.Errorf("%s anthropic stop_reason=%q, want max_tokens", tag, am.StopReason)
		}
	}
}

func TestStreamResponsesIncompleteStatusWithoutReasonConsistentWithAndWithoutOutputSnapshot(t *testing.T) {
	oc, _ := codec.Outbound("responses")
	mk := func(resp string) []ir.Event {
		dec := oc.NewStreamDecoder()
		feed := func(evName, data string) []ir.Event {
			evs, err := dec.Feed(evName, data)
			if err != nil {
				t.Fatalf("feed: %v", err)
			}
			return evs
		}
		var all []ir.Event
		all = append(all, feed("response.created", `{"type":"response.created","response":{"id":"r_inc","object":"response","status":"in_progress","model":"gpt-test"}}`)...)
		all = append(all, feed("response.output_item.done", `{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc1","call_id":"c1","name":"f","arguments":"{}"}}`)...)
		all = append(all, feed("response.incomplete", `{"type":"response.incomplete","response":`+resp+`}`)...)
		all = append(all, dec.Finish()...)
		return all
	}
	for tag, resp := range map[string]string{
		"with_output":    `{"id":"r_inc","object":"response","status":"incomplete","incomplete_details":null,"model":"gpt-test","output":[{"type":"function_call","id":"fc1","call_id":"c1","name":"f","arguments":"{}"}]}`,
		"without_output": `{"id":"r_inc","object":"response","status":"incomplete","incomplete_details":null,"model":"gpt-test"}`,
	} {
		agg := &ir.Aggregator{}
		for _, ev := range mk(resp) {
			agg.Add(ev)
		}
		got := agg.Response()
		if got.StopReason != ir.StopMaxTokens {
			t.Errorf("%s stream StopReason=%q, want max_tokens", tag, got.StopReason)
		}
	}
}
