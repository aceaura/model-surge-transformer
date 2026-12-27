package anthropic

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR45CompactionIterationsFoldedIntoUsage(t *testing.T) {
	body := []byte(`{"id":"msg_1","type":"message","role":"assistant","model":"claude-test",` +
		`"content":[{"type":"text","text":"hi"}],"stop_reason":"end_turn",` +
		`"usage":{"input_tokens":120,"output_tokens":30,` +
		`"cache_read_input_tokens":500,"cache_creation_input_tokens":40,` +
		`"iterations":[` +
		`{"type":"compaction","input_tokens":800,"output_tokens":200,"cache_read_input_tokens":100,"cache_creation_input_tokens":50},` +
		`{"type":"message","input_tokens":120,"output_tokens":30,"cache_read_input_tokens":500,"cache_creation_input_tokens":40},` +
		`{"type":"advisor_message","model":"claude-opus","input_tokens":9999,"output_tokens":888,"cache_read_input_tokens":777,"cache_creation_input_tokens":666}` +
		`]}}`)
	resp, err := DecodeResponse(body)
	if err != nil {
		t.Fatalf("DecodeResponse: %v", err)
	}
	// executor = compaction + message；advisor_message 按另一模型费率排除。
	if resp.Usage.InputTokens != 920 || resp.Usage.OutputTokens != 230 {
		t.Fatalf("input/output = %d/%d, want 920/230", resp.Usage.InputTokens, resp.Usage.OutputTokens)
	}
	if resp.Usage.CacheReadTokens != 600 || resp.Usage.CacheWriteTokens != 90 {
		t.Fatalf("cache read/write = %d/%d, want 600/90", resp.Usage.CacheReadTokens, resp.Usage.CacheWriteTokens)
	}
	if !bytes.Contains(resp.Usage.Iterations, []byte(`"advisor_message"`)) {
		t.Fatalf("raw iterations not preserved: %s", resp.Usage.Iterations)
	}
	// 同族 Anthropic 重编码仍带回原文 iterations，客户端可按 type 自行拆分 advisor。
	out, err := EncodeResponse(resp)
	if err != nil {
		t.Fatalf("EncodeResponse: %v", err)
	}
	if !bytes.Contains(out, []byte(`"advisor_message"`)) || !bytes.Contains(out, []byte(`"input_tokens":920`)) {
		t.Fatalf("re-encoded anthropic body wrong: %s", out)
	}
}

func TestR45FallbackAndAdvisorOnlyKeepTopLevel(t *testing.T) {
	cases := []struct {
		name string
		iter string
	}{
		{
			name: "fallback_message present",
			iter: `[{"type":"message","input_tokens":50,"output_tokens":0},` +
				`{"type":"fallback_message","input_tokens":120,"output_tokens":30}]`,
		},
		{
			name: "only advisor_message",
			iter: `[{"type":"advisor_message","model":"m2","input_tokens":999,"output_tokens":888}]`,
		},
		{
			name: "legacy object shape or unknown types",
			iter: `{"compaction":{"input_tokens":3}}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{"id":"msg_1","type":"message","role":"assistant","model":"m",` +
				`"content":[],"stop_reason":"end_turn",` +
				`"usage":{"input_tokens":120,"output_tokens":30,"cache_read_input_tokens":50,"cache_creation_input_tokens":10,` +
				`"iterations":` + tc.iter + `}}`)
			resp, err := DecodeResponse(body)
			if err != nil {
				t.Fatalf("DecodeResponse: %v", err)
			}
			if resp.Usage.InputTokens != 120 || resp.Usage.OutputTokens != 30 ||
				resp.Usage.CacheReadTokens != 50 || resp.Usage.CacheWriteTokens != 10 {
				t.Fatalf("top-level usage should be untouched, got %+v", resp.Usage)
			}
			if len(resp.Usage.Iterations) == 0 {
				t.Fatal("raw iterations dropped")
			}
		})
	}
}

func TestR45IterationCacheTTLBreakdownAggregated(t *testing.T) {
	u := convertUsage(wireUsage{
		InputTokens: 10, OutputTokens: 5,
		Iterations: json.RawMessage(`[
			{"type":"compaction","input_tokens":100,"output_tokens":40,"cache_creation_input_tokens":30,"cache_creation":{"ephemeral_5m_input_tokens":20,"ephemeral_1h_input_tokens":10}},
			{"type":"message","input_tokens":50,"output_tokens":10,"cache_creation_input_tokens":15}
		]`),
	})
	// 第二项没给 cache_creation 明细：未明细分摊(45-30=15)进默认 5m 档，5m=20+15=35，两档之和 == 45。
	if u.CacheWriteTokens != 45 || u.CacheWrite5mTokens != 35 || u.CacheWrite1hTokens != 10 || !u.CacheWriteDetailsKnown {
		t.Fatalf("cache TTL aggregate wrong: %+v", u)
	}
}

func TestR45StreamMessageDeltaIterationsFolded(t *testing.T) {
	d := newStreamDecoder()
	_, err := d.Feed("message_start", `{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"m","content":[],"stop_reason":null,"usage":{"input_tokens":120,"output_tokens":1}}}`)
	if err != nil {
		t.Fatal(err)
	}
	evs, err := d.Feed("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":30,"iterations":[{"type":"compaction","input_tokens":800,"output_tokens":200},{"type":"message","input_tokens":120,"output_tokens":30}]}}`)
	if err != nil {
		t.Fatal(err)
	}
	var got *ir.Usage
	for _, ev := range evs {
		if ev.Type == ir.EvMessageDelta {
			got = ev.Usage
		}
	}
	if got == nil {
		t.Fatalf("no EvMessageDelta emitted: %+v", evs)
	}
	if got.InputTokens != 920 || got.OutputTokens != 230 {
		t.Fatalf("stream merged input/output = %d/%d, want 920/230", got.InputTokens, got.OutputTokens)
	}
	if !bytes.Contains(got.Iterations, []byte(`"compaction"`)) {
		t.Fatalf("stream merged iterations raw missing: %s", got.Iterations)
	}

	// 跨族桥接到 chat_completions：流式末帧 usage 应携带校正后的 executor 总量。
	ic, ok := codec.Inbound("chat_completions")
	if !ok {
		t.Fatal("chat_completions inbound codec missing")
	}
	enc := ic.NewStreamEncoder(&ir.Request{Model: "m"})
	var sse bytes.Buffer
	frames := []string{
		`{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"m","content":[],"stop_reason":null,"usage":{"input_tokens":120,"output_tokens":1}}}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":30,"iterations":[{"type":"compaction","input_tokens":800,"output_tokens":200},{"type":"message","input_tokens":120,"output_tokens":30}]}}`,
		`{"type":"message_stop"}`,
	}
	d3 := newStreamDecoder()
	for _, f := range frames {
		var hdr struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal([]byte(f), &hdr); err != nil {
			t.Fatal(err)
		}
		evs3, err := d3.Feed(hdr.Type, f)
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range evs3 {
			bs, err := enc.Encode(ev)
			if err != nil {
				t.Fatal(err)
			}
			for _, b := range bs {
				sse.Write(b)
			}
		}
	}
	for _, b := range enc.Finish() {
		sse.Write(b)
	}
	if !strings.Contains(sse.String(), `"prompt_tokens":920`) || !strings.Contains(sse.String(), `"completion_tokens":230`) {
		t.Fatalf("chat_completions stream usage missing compaction totals:\n%s", sse.String())
	}
}
