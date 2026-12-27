package codec_test

import (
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

func r259zaStreamAnthropicFromResponses(t *testing.T, sse string) string {
	t.Helper()
	upOC, ok := codec.Outbound("responses")
	if !ok {
		t.Fatal("responses outbound missing")
	}
	clIC, ok := codec.Inbound("anthropic")
	if !ok {
		t.Fatal("anthropic inbound missing")
	}
	br := bridge.New(upOC.NewStreamDecoder(), clIC.NewStreamEncoder(&ir.Request{Model: "gpt-5.2", Stream: true}))
	br.SetProtocols("responses", "anthropic")
	var sb strings.Builder
	for _, frame := range strings.Split(sse, "\n\n") {
		frame = strings.TrimSpace(frame)
		if frame == "" {
			continue
		}
		data := ""
		for _, line := range strings.Split(frame, "\n") {
			if strings.HasPrefix(line, "data:") {
				data += strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			}
		}
		bs, err := br.Feed("", data)
		if err != nil {
			t.Fatalf("bridge feed: %v", err)
		}
		for _, b := range bs {
			sb.Write(b)
		}
	}
	for _, b := range br.Finish() {
		sb.Write(b)
	}
	return sb.String()
}

func r259zaThinkingTextFromAnthropicSSE(t *testing.T, sse string) string {
	t.Helper()
	var out strings.Builder
	for _, line := range strings.Split(sse, "\n") {
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		raw := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if raw == "" || raw == "[DONE]" {
			continue
		}
		var m struct {
			Type  string `json:"type"`
			Delta struct {
				Type     string `json:"type"`
				Thinking string `json:"thinking"`
			} `json:"delta"`
		}
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatalf("bad anthropic SSE json %q: %v", raw, err)
		}
		if m.Type == "content_block_delta" && m.Delta.Type == "thinking_delta" {
			out.WriteString(m.Delta.Thinking)
		}
	}
	return out.String()
}

func r259zaMultiSummarySSE(part1Delta bool, fullDone bool) string {
	frames := []string{
		`{"type":"response.created","response":{"id":"resp_Wx9kLm2pQ7","object":"response","created_at":1700000000,"model":"gpt-5.2","status":"in_progress","output":[]}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs_0WxYzAbCdEf","summary":[]}}`,
		`{"type":"response.reasoning_summary_part.added","output_index":0,"item_id":"rs_0WxYzAbCdEf","summary_index":0,"part":{"type":"summary_text","text":""}}`,
		`{"type":"response.reasoning_summary_text.delta","output_index":0,"item_id":"rs_0WxYzAbCdEf","summary_index":0,"delta":"First summary. "}`,
		`{"type":"response.reasoning_summary_text.done","output_index":0,"item_id":"rs_0WxYzAbCdEf","summary_index":0,"text":"First summary. "}`,
		`{"type":"response.reasoning_summary_part.done","output_index":0,"item_id":"rs_0WxYzAbCdEf","summary_index":0,"part":{"type":"summary_text","text":"First summary. "}}`,
		`{"type":"response.reasoning_summary_part.added","output_index":0,"item_id":"rs_0WxYzAbCdEf","summary_index":1,"part":{"type":"summary_text","text":""}}`,
	}
	if part1Delta {
		if fullDone {
			frames = append(frames, `{"type":"response.reasoning_summary_text.delta","output_index":0,"item_id":"rs_0WxYzAbCdEf","summary_index":1,"delta":"Second "}`)
		} else {
			frames = append(frames, `{"type":"response.reasoning_summary_text.delta","output_index":0,"item_id":"rs_0WxYzAbCdEf","summary_index":1,"delta":"Second summary tail."}`)
		}
	}
	frames = append(frames,
		`{"type":"response.reasoning_summary_text.done","output_index":0,"item_id":"rs_0WxYzAbCdEf","summary_index":1,"text":"Second summary tail."}`,
		`{"type":"response.reasoning_summary_part.done","output_index":0,"item_id":"rs_0WxYzAbCdEf","summary_index":1,"part":{"type":"summary_text","text":"Second summary tail."}}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"rs_0WxYzAbCdEf","summary":[]}}`,
		`{"type":"response.completed","response":{"id":"resp_Wx9kLm2pQ7","object":"response","created_at":1700000000,"model":"gpt-5.2","status":"completed","output":[],"usage":{"input_tokens":10,"output_tokens":20,"total_tokens":30}}}`,
	)
	out := make([]string, 0, len(frames))
	for _, f := range frames {
		out = append(out, "data: "+f)
	}
	return strings.Join(out, "\n\n") + "\n\n"
}

func TestR259ZAMultiPartSummaryDoneOnlyPreservesLaterPart(t *testing.T) {
	out := r259zaStreamAnthropicFromResponses(t, r259zaMultiSummarySSE(false, false))
	if got := r259zaThinkingTextFromAnthropicSSE(t, out); got != "First summary. Second summary tail." {
		t.Fatalf("thinking text = %q, want %q\nSSE:\n%s", got, "First summary. Second summary tail.", out)
	}
}

func TestR259ZAMultiPartSummaryDoneBackfillsPartialLaterPart(t *testing.T) {
	out := r259zaStreamAnthropicFromResponses(t, r259zaMultiSummarySSE(true, true))
	if got := r259zaThinkingTextFromAnthropicSSE(t, out); got != "First summary. Second summary tail." {
		t.Fatalf("thinking text = %q, want %q\nSSE:\n%s", got, "First summary. Second summary tail.", out)
	}
}

func TestR259ZAMultiPartSummaryCompleteDeltasPositive(t *testing.T) {
	out := r259zaStreamAnthropicFromResponses(t, r259zaMultiSummarySSE(true, false))
	if got := r259zaThinkingTextFromAnthropicSSE(t, out); got != "First summary. Second summary tail." {
		t.Fatalf("thinking text = %q, want %q\nSSE:\n%s", got, "First summary. Second summary tail.", out)
	}
}

func TestR259ZASinglePartSummaryDoneOnlyPositive(t *testing.T) {
	sse := strings.Join([]string{
		`data: {"type":"response.created","response":{"id":"resp_Wx9kLm2pQ7","object":"response","created_at":1700000000,"model":"gpt-5.2","status":"in_progress","output":[]}}`,
		`data: {"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs_0WxYzAbCdEf","summary":[]}}`,
		`data: {"type":"response.reasoning_summary_text.done","output_index":0,"item_id":"rs_0WxYzAbCdEf","summary_index":0,"text":"Only summary"}`,
		`data: {"type":"response.reasoning_summary_part.done","output_index":0,"item_id":"rs_0WxYzAbCdEf","summary_index":0,"part":{"type":"summary_text","text":"Only summary"}}`,
		`data: {"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"rs_0WxYzAbCdEf","summary":[]}}`,
		`data: {"type":"response.completed","response":{"id":"resp_Wx9kLm2pQ7","object":"response","created_at":1700000000,"model":"gpt-5.2","status":"completed","output":[]}}`,
	}, "\n\n") + "\n\n"
	out := r259zaStreamAnthropicFromResponses(t, sse)
	if got := r259zaThinkingTextFromAnthropicSSE(t, out); got != "Only summary" {
		t.Fatalf("thinking text = %q, want %q", got, "Only summary")
	}
}
