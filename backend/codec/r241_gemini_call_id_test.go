// Target placement: backend/codec/r239q_candidate_a_test.go (package codec_test)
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

func r239qGeminiDecodeAgg(t *testing.T, frames []string) *ir.Response {
	t.Helper()
	oc, ok := codec.Outbound("gemini")
	if !ok {
		t.Fatal("gemini outbound codec not registered")
	}
	dec := oc.NewStreamDecoder()
	agg := &bridge.Aggregate{}
	for _, f := range frames {
		evs, err := dec.Feed("", f)
		if err != nil {
			t.Fatalf("gemini stream feed failed: %v", err)
		}
		agg.AddAll(evs)
	}
	agg.AddAll(dec.Finish())
	resp := agg.Response()
	if resp == nil {
		t.Fatal("aggregator returned nil response")
	}
	return resp
}

func r239qToolSummary(resp *ir.Response) [][2]string {
	var out [][2]string
	for _, b := range resp.Content {
		if b.Type == ir.BlockToolUse && b.ToolUse != nil {
			out = append(out, [2]string{b.ToolUse.Name, b.ToolUse.Input})
		}
	}
	return out
}

func r239qCheckUniqueToolIDs(t *testing.T, resp *ir.Response) {
	t.Helper()
	seen := map[string]bool{}
	for _, b := range resp.Content {
		if b.Type == ir.BlockToolUse && b.ToolUse != nil {
			id := b.ToolUse.ID
			if id == "" {
				t.Errorf("tool %q has empty ID", b.ToolUse.Name)
			}
			if seen[id] {
				t.Errorf("duplicate tool ID %q across distinct tool_use blocks", id)
			}
			seen[id] = true
		}
	}
}

func r239qGeminiBridgeClientTools(t *testing.T, clientProto string, frames []string) [][2]string {
	t.Helper()
	upOC, _ := codec.Outbound("gemini")
	inIC, ok := codec.Inbound(clientProto)
	if !ok {
		t.Fatalf("%s inbound codec missing", clientProto)
	}
	s := bridge.New(upOC.NewStreamDecoder(), inIC.NewStreamEncoder(&ir.Request{Model: "gemini-2.5-pro", Stream: true}))
	var sse bytes.Buffer
	for _, f := range frames {
		fs, err := s.Feed("", f)
		if err != nil {
			t.Fatalf("bridge feed: %v", err)
		}
		for _, b := range fs {
			sse.Write(b)
		}
	}
	for _, b := range s.Finish() {
		sse.Write(b)
	}
	var out [][2]string
	switch clientProto {
	case "chat_completions":
		argByIdx := map[int]*strings.Builder{}
		nameByIdx := map[int]string{}
		sc := codec.NewFrameScanner(bytes.NewReader(sse.Bytes()))
		for sc.Scan() {
			var chunk struct {
				Choices []struct {
					Delta struct {
						ToolCalls []struct {
							Index    int `json:"index"`
							Function struct {
								Name      string `json:"name"`
								Arguments string `json:"arguments"`
							} `json:"function"`
						} `json:"tool_calls"`
					} `json:"delta"`
				} `json:"choices"`
			}
			if err := json.Unmarshal([]byte(sc.Frame().Data), &chunk); err != nil {
				continue
			}
			for _, c := range chunk.Choices {
				for _, tc := range c.Delta.ToolCalls {
					if argByIdx[tc.Index] == nil {
						argByIdx[tc.Index] = &strings.Builder{}
					}
					if tc.Function.Name != "" {
						nameByIdx[tc.Index] = tc.Function.Name
					}
					argByIdx[tc.Index].WriteString(tc.Function.Arguments)
				}
			}
		}
		for i := 0; argByIdx[i] != nil; i++ {
			out = append(out, [2]string{nameByIdx[i], argByIdx[i].String()})
		}
	case "anthropic":
		argsByIdx := map[int]*strings.Builder{}
		nameByIdx := map[int]string{}
		order := []int{}
		sc := codec.NewFrameScanner(bytes.NewReader(sse.Bytes()))
		for sc.Scan() {
			f := sc.Frame()
			switch f.Event {
			case "content_block_start":
				var ev struct {
					Index        int `json:"index"`
					ContentBlock struct {
						Type string `json:"type"`
						Name string `json:"name"`
					} `json:"content_block"`
				}
				if json.Unmarshal([]byte(f.Data), &ev) == nil && ev.ContentBlock.Type == "tool_use" {
					order = append(order, ev.Index)
					nameByIdx[ev.Index] = ev.ContentBlock.Name
					argsByIdx[ev.Index] = &strings.Builder{}
				}
			case "content_block_delta":
				var ev struct {
					Index int `json:"index"`
					Delta struct {
						Type        string `json:"type"`
						PartialJSON string `json:"partial_json"`
					} `json:"delta"`
				}
				if json.Unmarshal([]byte(f.Data), &ev) == nil && ev.Delta.Type == "input_json_delta" {
					if argsByIdx[ev.Index] != nil {
						argsByIdx[ev.Index].WriteString(ev.Delta.PartialJSON)
					}
				}
			}
		}
		for _, idx := range order {
			out = append(out, [2]string{nameByIdx[idx], argsByIdx[idx].String()})
		}
	default:
		t.Fatalf("unsupported client proto in helper: %s", clientProto)
	}
	return out
}

// Target 1: two parallel functionCall parts in the SAME Gemini SSE frame sharing a
// non-empty id must both survive (not be merged/deduped as a snapshot repeat).
func TestR239QASameFrameDuplicateIDParallelCalls(t *testing.T) {
	frames := []string{
		`{"candidates":[{"index":0,"content":{"role":"model","parts":[{"functionCall":{"id":"fc_shared_7","name":"alpha","args":{"i":1}}},{"functionCall":{"id":"fc_shared_7","name":"beta","args":{"i":2}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":9,"totalTokenCount":21}}`,
	}
	resp := r239qGeminiDecodeAgg(t, frames)
	got := r239qToolSummary(resp)
	want := [][2]string{{"alpha", `{"i":1}`}, {"beta", `{"i":2}`}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("same-frame parallel calls with reused id lost or altered: got=%v want=%v", got, want)
	}
	r239qCheckUniqueToolIDs(t, resp)

	for _, cl := range []string{"chat_completions", "anthropic"} {
		ct := r239qGeminiBridgeClientTools(t, cl, frames)
		if len(ct) != 2 || ct[0] != want[0] || ct[1] != want[1] {
			t.Fatalf("%s client saw %v, want %v", cl, ct, want)
		}
	}
}

// Target 2: distinct tool calls across different Gemini SSE frames reusing the same
// upstream id (different names/args) are not cross-frame snapshot repeats and must survive.
func TestR239QACrossFrameReusedIDDistinctCalls(t *testing.T) {
	frames := []string{
		`{"candidates":[{"index":0,"content":{"role":"model","parts":[{"functionCall":{"id":"fc_reuse_9","name":"get_weather","args":{"city":"SF"}}}]}}]}`,
		`{"candidates":[{"index":0,"content":{"role":"model","parts":[{"functionCall":{"id":"fc_reuse_9","name":"get_time","args":{"tz":"UTC"}}}]}}]}`,
		`{"candidates":[{"index":0,"content":{"role":"model","parts":[{"functionCall":{"id":"fc_other_3","name":"wrap_up","args":{}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":20,"candidatesTokenCount":15,"totalTokenCount":35}}`,
	}
	resp := r239qGeminiDecodeAgg(t, frames)
	got := r239qToolSummary(resp)
	if len(got) != 3 || got[0][0] != "get_weather" || got[1][0] != "get_time" || got[2][0] != "wrap_up" {
		t.Fatalf("distinct calls sharing upstream id were dropped/merged: got=%v", got)
	}
	r239qCheckUniqueToolIDs(t, resp)
	ct := r239qGeminiBridgeClientTools(t, "chat_completions", frames)
	if len(ct) != 3 || ct[1][0] != "get_time" || ct[1][1] != `{"tz":"UTC"}` {
		t.Fatalf("chat client tool calls wrong: %v", ct)
	}
}

// Target 3: non-stream Gemini JSON with two parallel functionCall parts reusing the same
// id must yield two blocks with distinct non-empty tool IDs.
func TestR239QANonStreamDuplicateFunctionCallIDs(t *testing.T) {
	oc, _ := codec.Outbound("gemini")
	body := []byte(`{"candidates":[{"index":0,"content":{"role":"model","parts":[{"functionCall":{"id":"fc_ns_dup_5","name":"task_one","args":{"n":1}}},{"functionCall":{"id":"fc_ns_dup_5","name":"task_two","args":{"n":2}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":8,"candidatesTokenCount":10,"totalTokenCount":18}}`)
	resp, err := oc.DecodeResponse(body)
	if err != nil {
		t.Fatalf("DecodeResponse: %v", err)
	}
	got := r239qToolSummary(resp)
	want := [][2]string{{"task_one", `{"n":1}`}, {"task_two", `{"n":2}`}}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("non-stream tool summary = %v, want %v", got, want)
	}
	r239qCheckUniqueToolIDs(t, resp)
}

// Positive control 1: cross-frame identical cumulative snapshot repeats still dedup
// to a single call and preserve the upstream id; distinct ids both survive.
func TestR239QAPositiveSnapshotDedupAndDistinctIDs(t *testing.T) {
	f1 := `{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"fc_snap_1","name":"get_weather","args":{"city":"Paris"}}}]}}]}`
	f2 := `{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"fc_snap_1","name":"get_weather","args":{"city":"Paris"}}},{"functionCall":{"id":"fc_snap_2","name":"get_weather","args":{"city":"Paris"}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":8,"totalTokenCount":18}}`
	resp := r239qGeminiDecodeAgg(t, []string{f1, f2})
	got := r239qToolSummary(resp)
	if len(got) != 2 || got[0][0] != "get_weather" || got[1][0] != "get_weather" {
		t.Fatalf("expected snapshot repeat deduped and new distinct-id call kept, got %v", got)
	}
	r239qCheckUniqueToolIDs(t, resp)
}

// Positive control 2: no-id function calls are never merged and get unique IDs.
func TestR239QAPositiveNoIDCallsStayDistinct(t *testing.T) {
	f := `{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"ping","args":{"x":1}}}]}}]}`
	frames := []string{f, `{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"ping","args":{"x":1}}}]}}]}`, `{"candidates":[{"index":0,"finishReason":"STOP"}]}`}
	resp := r239qGeminiDecodeAgg(t, frames)
	got := r239qToolSummary(resp)
	if len(got) != 2 || got[0][1] != `{"x":1}` || got[1][1] != `{"x":1}` {
		t.Fatalf("expected 2 no-id calls, got %v", got)
	}
	r239qCheckUniqueToolIDs(t, resp)
}
