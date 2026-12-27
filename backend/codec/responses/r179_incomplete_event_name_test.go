package responses

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/bridge"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r179FeedStream(t *testing.T, raw string) ([]ir.Event, ir.Response) {
	t.Helper()
	d := newStreamDecoder()
	sc := codec.NewFrameScanner(strings.NewReader(raw))
	var evs []ir.Event
	for sc.Scan() {
		f := sc.Frame()
		out, err := d.Feed(f.Event, f.Data)
		if err != nil {
			t.Fatalf("Feed: %v", err)
		}
		evs = append(evs, out...)
	}
	evs = append(evs, d.Finish()...)
	agg := ir.Aggregator{}
	for _, ev := range evs {
		agg.Add(ev)
	}
	return evs, *agg.Response()
}

const r179Created = "event: response.created\ndata: {\"type\":\"response.created\",\"sequence_number\":0,\"response\":{\"id\":\"resp_1\",\"object\":\"response\",\"created_at\":1700000000,\"status\":\"in_progress\",\"model\":\"gpt-4o\",\"output\":[]}}\n\n"

func TestR179IncompleteEventMissingOrContradictoryStatus(t *testing.T) {
	cases := map[string]string{
		"d1_no_status": r179Created +
			"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"sequence_number\":1,\"item_id\":\"msg_1\",\"output_index\":0,\"content_index\":0,\"delta\":\"partial\"}\n\n" +
			"event: response.incomplete\ndata: {\"type\":\"response.incomplete\",\"sequence_number\":2,\"response\":{\"id\":\"resp_1\",\"object\":\"response\",\"created_at\":1700000000,\"model\":\"gpt-4o\"}}\n\n",
		"d2_completed_status": r179Created +
			"event: response.incomplete\ndata: {\"type\":\"response.incomplete\",\"sequence_number\":1,\"response\":{\"id\":\"resp_1\",\"object\":\"response\",\"created_at\":1700000000,\"status\":\"completed\",\"model\":\"gpt-4o\",\"output\":[]}}\n\n",
		"d3_with_closed_tool": r179Created +
			"event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"sequence_number\":1,\"output_index\":0,\"item\":{\"id\":\"fc_1\",\"type\":\"function_call\",\"status\":\"completed\",\"call_id\":\"call_1\",\"name\":\"get_weather\",\"arguments\":\"{\\\"city\\\":\\\"SF\\\"}\"}}\n\n" +
			"event: response.incomplete\ndata: {\"type\":\"response.incomplete\",\"sequence_number\":2,\"response\":{\"id\":\"resp_t\",\"object\":\"response\",\"created_at\":1700000000,\"model\":\"gpt-4o\",\"output\":[],\"usage\":{\"input_tokens\":10,\"output_tokens\":100,\"total_tokens\":110}}}\n\n",
		"d3b_output_snapshot_tool": r179Created +
			"event: response.incomplete\ndata: {\"type\":\"response.incomplete\",\"sequence_number\":1,\"response\":{\"id\":\"resp_1\",\"model\":\"gpt-4o\",\"output\":[{\"type\":\"function_call\",\"id\":\"fc_1\",\"call_id\":\"call_1\",\"name\":\"get_weather\",\"arguments\":\"{\\\"city\\\":\\\"SF\\\"}\"}]}}\n\n",
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			evs, resp := r179FeedStream(t, raw)
			if resp.StopReason != ir.StopMaxTokens {
				t.Errorf("aggregated StopReason=%q want max_tokens", resp.StopReason)
			}
			var deltaCount, msgStopCount, toolDeltaStops int
			for _, ev := range evs {
				if ev.Type == ir.EvMessageDelta {
					deltaCount++
					if ev.StopReason == ir.StopToolUse {
						toolDeltaStops++
					}
				}
				if ev.Type == ir.EvMessageStop {
					msgStopCount++
				}
			}
			if deltaCount != 1 || msgStopCount != 1 || toolDeltaStops != 0 {
				t.Errorf("terminal events: delta=%d msgStop=%d toolDelta=%d", deltaCount, msgStopCount, toolDeltaStops)
			}
		})
	}
}

func TestR179ExplicitReasonsRefusalAndFailurePreserved(t *testing.T) {
	cases := []struct{ name, inner, want string }{
		{"content_filter", `"status":"incomplete","incomplete_details":{"reason":"content_filter"}`, "content_filter"},
		{"max_messages", `"status":"incomplete","incomplete_details":{"reason":"max_messages"}`, "max_messages"},
		{"steered", `"status":"incomplete","incomplete_details":{"reason":"steered"}`, "steered"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, resp := r179FeedStream(t, r179Created+"event: response.incomplete\ndata: {\"type\":\"response.incomplete\",\"response\":{\"id\":\"r1\","+tc.inner+"}}\n\n")
			if string(resp.StopReason) != tc.want {
				t.Errorf("explicit reason %s stop=%q", tc.want, resp.StopReason)
			}
		})
	}
	// 失败载荷仍只发 EvError，不发正常终止。
	evs, _ := r179FeedStream(t, r179Created+"event: response.incomplete\ndata: {\"type\":\"response.incomplete\",\"response\":{\"id\":\"r1\",\"status\":\"failed\"}}\n\n")
	for _, ev := range evs {
		if ev.Type == ir.EvMessageStop {
			t.Errorf("failed payload must not emit EvMessageStop")
		}
	}
}

func TestR179BridgeFourProtocolTerminals(t *testing.T) {
	raw := r179Created +
		"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"sequence_number\":1,\"item_id\":\"msg_1\",\"output_index\":0,\"content_index\":0,\"delta\":\"partial\"}\n\n" +
		"event: response.incomplete\ndata: {\"type\":\"response.incomplete\",\"sequence_number\":2,\"response\":{\"id\":\"resp_1\",\"object\":\"response\",\"created_at\":1700000000,\"model\":\"gpt-4o\"}}\n\n"

	respOut, _ := codec.Outbound("responses")
	cases := []struct {
		proto, reqBody, wantSub string
	}{
		{"anthropic", `{"model":"m","max_tokens":10,"messages":[{"role":"user","content":"hi"}],"stream":true}`, `"stop_reason":"max_tokens"`},
		{"chat_completions", `{"model":"m","messages":[{"role":"user","content":"hi"}],"stream":true}`, `"finish_reason":"length"`},
		{"responses", `{"model":"m","input":"hi","stream":true}`, `"type":"response.incomplete"`},
		{"gemini", `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`, `"finishReason":"MAX_TOKENS"`},
	}
	for _, tc := range cases {
		t.Run(tc.proto, func(t *testing.T) {
			ic, _ := codec.Inbound(tc.proto)
			ireq, err := ic.DecodeRequest([]byte(tc.reqBody))
			if err != nil {
				t.Fatal(err)
			}
			br := bridge.New(respOut.NewStreamDecoder(), ic.NewStreamEncoder(ireq))
			var sb strings.Builder
			sc := codec.NewFrameScanner(strings.NewReader(raw))
			for sc.Scan() {
				f := sc.Frame()
				frames, err := br.Feed(f.Event, f.Data)
				if err != nil {
					t.Fatal(err)
				}
				for _, fr := range frames {
					sb.Write(fr)
					sb.WriteString("\n\n")
				}
			}
			for _, fr := range br.Finish() {
				sb.Write(fr)
				sb.WriteString("\n\n")
			}
			out := sb.String()
			if !strings.Contains(out, tc.wantSub) {
				t.Errorf("%s missing %s in:\n%s", tc.proto, tc.wantSub, out)
			}
			if tc.proto == "responses" && strings.Contains(out, `"type":"response.completed"`) {
				t.Errorf("responses must emit response.incomplete, got completed:\n%s", out)
			}
		})
	}
}
