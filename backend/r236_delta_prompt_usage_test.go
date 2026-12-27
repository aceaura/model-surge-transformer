package transformer_test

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
)

func r233yCARunClientStream(t *testing.T, cl, raw string) []map[string]any {
	t.Helper()
	oc, ok := codec.Outbound("anthropic")
	if !ok {
		t.Fatal("no anthropic outbound codec")
	}
	ic, ok := codec.Inbound(cl)
	if !ok {
		t.Fatalf("no %s inbound codec", cl)
	}
	s := bridge.New(oc.NewStreamDecoder(), ic.NewStreamEncoder(nil))
	var frames [][]byte
	sc := codec.NewFrameScanner(strings.NewReader(raw))
	for sc.Scan() {
		fr := sc.Frame()
		out, err := s.Feed(fr.Event, fr.Data)
		if err != nil {
			t.Fatalf("Feed(%s): %v", cl, err)
		}
		frames = append(frames, out...)
	}
	frames = append(frames, s.Finish()...)

	payloads := strings.Builder{}
	for _, fr := range frames {
		payloads.Write(fr)
		payloads.WriteString("\n\n")
	}
	var objs []map[string]any
	ps := codec.NewFrameScanner(strings.NewReader(payloads.String()))
	for ps.Scan() {
		f := ps.Frame()
		if strings.TrimSpace(f.Data) == "" || strings.TrimSpace(f.Data) == "[DONE]" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(f.Data), &m); err != nil {
			t.Fatalf("unmarshal client chunk %q: %v", f.Data, err)
		}
		objs = append(objs, m)
	}
	if len(objs) == 0 {
		t.Fatalf("no client JSON frames produced for %s; raw=%s", cl, payloads.String())
	}
	return objs
}

const r233yCAAnthPromptStart = `data: {"type":"message_start","message":{"id":"msg_01WxYzAbCd","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[],"stop_reason":null,"usage":{"input_tokens":30,"cache_creation_input_tokens":10,"cache_read_input_tokens":50,"output_tokens":1}}}` + "\n\n" +
	`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}` + "\n\n" +
	`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}` + "\n\n" +
	`data: {"type":"content_block_stop","index":0}` + "\n\n"

const r233yCAAnthPromptDelta = `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":20,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":7}}` + "\n\n" +
	`data: {"type":"message_stop"}` + "\n\n"

const r233yCAAnthPromptOmittedDelta = `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":7}}` + "\n\n" +
	`data: {"type":"message_stop"}` + "\n\n"

func r233yCAFindLastUsage(objs []map[string]any, key string) map[string]any {
	var last map[string]any
	for _, o := range objs {
		if u, ok := o[key].(map[string]any); ok && u != nil {
			last = u
		}
	}
	return last
}

func r233yCANum(m map[string]any, k string) int64 {
	if m == nil {
		return -99999
	}
	if v, ok := m[k].(float64); ok {
		return int64(v)
	}
	return -99999
}

func TestR233YCACandidateAChatStreamAnthropicDeltaPromptZero(t *testing.T) {
	objs := r233yCARunClientStream(t, "chat_completions", r233yCAAnthPromptStart+r233yCAAnthPromptDelta)
	u := r233yCAFindLastUsage(objs, "usage")
	if u == nil {
		t.Fatal("missing trailing Chat usage chunk")
	}
	cached := int64(0)
	if pd, ok := u["prompt_tokens_details"].(map[string]any); ok {
		cached = r233yCANum(pd, "cached_tokens")
	}
	if got := r233yCANum(u, "prompt_tokens"); got != 20 {
		t.Errorf("prompt_tokens = %d, want 20 (fresh input only after explicit cache_read=0 overwrite)", got)
	}
	if cached != 0 {
		t.Errorf("cached_tokens = %d, want 0 (message_delta cache_read_input_tokens=0 must overwrite)", cached)
	}
	if got := r233yCANum(u, "completion_tokens"); got != 7 {
		t.Errorf("completion_tokens = %d, want 7", got)
	}
}

func TestR233YCACandidateAResponsesStreamAnthropicDeltaPromptZero(t *testing.T) {
	objs := r233yCARunClientStream(t, "responses", r233yCAAnthPromptStart+r233yCAAnthPromptDelta)
	var u map[string]any
	for _, o := range objs {
		if rt, _ := o["type"].(string); rt == "response.completed" {
			if resp, ok := o["response"].(map[string]any); ok {
				if um, ok := resp["usage"].(map[string]any); ok {
					u = um
				}
			}
		}
	}
	if u == nil {
		t.Fatal("missing response.completed usage")
	}
	cached := int64(0)
	if d, ok := u["input_tokens_details"].(map[string]any); ok {
		cached = r233yCANum(d, "cached_tokens")
	}
	if got := r233yCANum(u, "input_tokens"); got != 20 {
		t.Errorf("input_tokens = %d, want 20", got)
	}
	if cached != 0 {
		t.Errorf("cached_tokens = %d, want 0", cached)
	}
	if got := r233yCANum(u, "output_tokens"); got != 7 {
		t.Errorf("output_tokens = %d, want 7", got)
	}
}

func TestR233YCACandidateAGeminiStreamAnthropicDeltaPromptZero(t *testing.T) {
	objs := r233yCARunClientStream(t, "gemini", r233yCAAnthPromptStart+r233yCAAnthPromptDelta)
	u := r233yCAFindLastUsage(objs, "usageMetadata")
	if u == nil {
		t.Fatal("missing Gemini usageMetadata")
	}
	if got := r233yCANum(u, "promptTokenCount"); got != 20 {
		t.Errorf("promptTokenCount = %d, want 20", got)
	}
	cached := int64(0)
	if _, ok := u["cachedContentTokenCount"]; ok {
		cached = r233yCANum(u, "cachedContentTokenCount")
	}
	if cached != 0 {
		t.Errorf("cachedContentTokenCount = %d, want 0", cached)
	}
}

func TestR233YCACandidateAAggregatorAnthropicDeltaInputZero(t *testing.T) {
	raw := strings.ReplaceAll(r233yCAAnthPromptStart+r233yCAAnthPromptDelta, `"input_tokens":20`, `"input_tokens":0`)
	oc, _ := codec.Outbound("anthropic")
	dec := oc.NewStreamDecoder()
	var agg bridge.Aggregate
	sc := codec.NewFrameScanner(strings.NewReader(raw))
	for sc.Scan() {
		f := sc.Frame()
		evs, err := dec.Feed(f.Event, f.Data)
		if err != nil {
			t.Fatalf("decode: %v", err)
		}
		agg.AddAll(evs)
	}
	agg.AddAll(dec.Finish())
	resp := agg.Response()
	if resp == nil {
		t.Fatal("nil aggregated response")
	}
	if resp.Usage.InputTokens != 0 {
		t.Errorf("InputTokens = %d, want 0 (explicit message_delta input_tokens:0 must overwrite)", resp.Usage.InputTokens)
	}
	if resp.Usage.CacheReadTokens != 0 || resp.Usage.CacheWriteTokens != 0 {
		t.Errorf("cache tokens = (%d,%d), want (0,0)", resp.Usage.CacheReadTokens, resp.Usage.CacheWriteTokens)
	}
	if resp.Usage.OutputTokens != 7 {
		t.Errorf("OutputTokens = %d, want 7", resp.Usage.OutputTokens)
	}
}

func TestR233YCACandidateAOmittedPromptKeepsStartUsageControl(t *testing.T) {
	objs := r233yCARunClientStream(t, "chat_completions", r233yCAAnthPromptStart+r233yCAAnthPromptOmittedDelta)
	u := r233yCAFindLastUsage(objs, "usage")
	if u == nil {
		t.Fatal("missing trailing Chat usage chunk")
	}
	cached := int64(0)
	if pd, ok := u["prompt_tokens_details"].(map[string]any); ok {
		cached = r233yCANum(pd, "cached_tokens")
	}
	// Omitted prompt keys keep message_start counters: 30 fresh + 50 read + 10 write = 90.
	if got := r233yCANum(u, "prompt_tokens"); got != 90 {
		t.Errorf("prompt_tokens = %d, want 90 (omitted prompt keys must preserve message_start)", got)
	}
	if cached != 50 {
		t.Errorf("cached_tokens = %d, want 50", cached)
	}

	oc, _ := codec.Outbound("anthropic")
	dec := oc.NewStreamDecoder()
	var agg bridge.Aggregate
	sc := codec.NewFrameScanner(strings.NewReader(r233yCAAnthPromptStart + r233yCAAnthPromptOmittedDelta))
	for sc.Scan() {
		f := sc.Frame()
		evs, err := dec.Feed(f.Event, f.Data)
		if err != nil {
			t.Fatal(err)
		}
		agg.AddAll(evs)
	}
	agg.AddAll(dec.Finish())
	resp := agg.Response()
	if resp == nil {
		t.Fatal("nil aggregated response")
	}
	if resp.Usage.InputTokens != 30 || resp.Usage.CacheReadTokens != 50 || resp.Usage.CacheWriteTokens != 10 || resp.Usage.OutputTokens != 7 {
		t.Errorf("omitted prompt keys altered aggregate usage: %+v", resp.Usage)
	}
}
