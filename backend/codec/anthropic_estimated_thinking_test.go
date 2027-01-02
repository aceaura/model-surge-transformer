package codec_test

// Placement: backend/codec/anthropic_estimated_thinking_test.go
// Package: codec_test
//
// anthropic 响应侧流式 thinking_delta 帧携带思考 token 进度估算增量。官方 beta
// BetaThinkingDelta.estimated_tokens（anthropic/types/beta/beta_thinking_delta.py:12，
// Optional[int]，thinking-token-count-2026-05-13 beta）：thinking.display 解析为
// "omitted"（思考正文隐藏、只回签名）且本帧该报数时，上游下发本思考块已产出 token
// 的粗粒度 running 估算增量，客户端累加各帧增量做进度指示（usage.output_tokens 仍是
// 权威计费量）。IR 响应模型没有承载流式思考进度估算的槽位（ir.Usage.ReasoningTokens
// 是终态权威分解，不是流式进度 hint）。基线 streamDelta 未建模该键→json.Unmarshal
// 静默吞掉、零注记：display=omitted 时客户端既看不到思考正文、又拿不到进度估算，
// 无从知道上游究竟思考了多少，与同结构 usage.speed/service_tier/inference_geo 等
// 可观测性回执都已建模或注记带回的纪律不一致。
//
// 以下钉住 note-only 加性修复：真载荷（可解析整数增量）累加经独立构造器
// EstimatedThinkingTokensDropNote 报出（流式按响应级聚合成单一总量整流报一次），
// 思考正文增量与停因照常不受影响；null/缺省/非整数/负值空壳贡献 0（规则 a），
// 且非整数畸形值不新增拒绝路径；estimated_tokens 仅流式 thinking_delta 帧携带，
// 非流式响应无此键、不误报。

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

const (
	x3EstMarker = "dropped the upstream thinking-token estimate"
	x3EstStart  = `{"type":"message_start","message":{"id":"msg_01X3Est","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":0}}}`
	x3EstBlock  = `{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`
	x3EstStop   = `{"type":"content_block_stop","index":0}`
	x3EstDelta  = `{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":5}}`
	x3EstEnd    = `{"type":"message_stop"}`
)

// x3EstThinkingDelta 构造一条携带 estimated_tokens 的 thinking_delta 帧。
func x3EstThinkingDelta(est string) string {
	return `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"let me think","estimated_tokens":` + est + `}}`
}

// x3EstThinkingDeltaNoEst 构造一条不带 estimated_tokens 的 thinking_delta 帧。
const x3EstThinkingDeltaNoEst = `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"let me think"}}`

func x3EstHasNote(notes []string, sub string) bool {
	for _, n := range notes {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

func x3EstStreamNotes(t *testing.T, frames ...[2]string) []string {
	t.Helper()
	oc, ok := codec.Outbound("anthropic")
	if !ok {
		t.Fatal("anthropic outbound missing")
	}
	dec := oc.NewStreamDecoder()
	for _, f := range frames {
		if _, err := dec.Feed(f[0], f[1]); err != nil {
			t.Fatalf("anthropic stream Feed %q: %v", f[0], err)
		}
	}
	dec.Finish()
	sn, ok := dec.(codec.StreamNotes)
	if !ok {
		t.Fatal("anthropic stream decoder does not implement StreamNotes")
	}
	return sn.Notes()
}

// TestR521X3AnthropicEstimatedThinkingStream 流式：thinking_delta 携带真载荷
// estimated_tokens 必须经独立注记报出，累加总量正确，思考正文增量不受影响。
func TestR521X3AnthropicEstimatedThinkingStream(t *testing.T) {
	oc, _ := codec.Outbound("anthropic")
	dec := oc.NewStreamDecoder()
	var thinking strings.Builder
	feed := func(ev, data string) {
		evs, err := dec.Feed(ev, data)
		if err != nil {
			t.Fatalf("Feed %q: %v", ev, err)
		}
		for _, e := range evs {
			if e.Type == ir.EvThinkingDelta {
				thinking.WriteString(e.Text)
			}
		}
	}
	feed("message_start", x3EstStart)
	feed("content_block_start", x3EstBlock)
	feed("content_block_delta", x3EstThinkingDelta("50"))
	feed("content_block_delta", x3EstThinkingDelta("30"))
	feed("content_block_stop", x3EstStop)
	feed("message_delta", x3EstDelta)
	feed("message_stop", x3EstEnd)
	dec.Finish()
	notes := dec.(codec.StreamNotes).Notes()
	if !x3EstHasNote(notes, x3EstMarker) || !x3EstHasNote(notes, "estimated_tokens totaling 80") {
		t.Fatalf("estimated thinking note missing or wrong total, notes=%v", notes)
	}
	if thinking.String() != "let me thinklet me think" {
		t.Fatalf("thinking delta text changed: %q", thinking.String())
	}
}

// TestR521X3AnthropicEstimatedThinkingShells 空壳（null/缺省/非整数/负值/浮点）
// 贡献 0、不出注记（规则 a），且畸形值不新增拒绝路径。
func TestR521X3AnthropicEstimatedThinkingShells(t *testing.T) {
	for _, est := range []string{"null", `"50"`, "true", "-5", "1.5", "{}", "[]"} {
		notes := x3EstStreamNotes(t,
			[2]string{"message_start", x3EstStart},
			[2]string{"content_block_start", x3EstBlock},
			[2]string{"content_block_delta", x3EstThinkingDelta(est)},
			[2]string{"content_block_stop", x3EstStop},
			[2]string{"message_delta", x3EstDelta},
			[2]string{"message_stop", x3EstEnd},
		)
		if x3EstHasNote(notes, x3EstMarker) {
			t.Fatalf("empty shell estimated_tokens=%s reported: notes=%v", est, notes)
		}
	}
	// 缺省（不带 estimated_tokens 键）同样沉默。
	notes := x3EstStreamNotes(t,
		[2]string{"message_start", x3EstStart},
		[2]string{"content_block_start", x3EstBlock},
		[2]string{"content_block_delta", x3EstThinkingDeltaNoEst},
		[2]string{"content_block_stop", x3EstStop},
		[2]string{"message_delta", x3EstDelta},
		[2]string{"message_stop", x3EstEnd},
	)
	if x3EstHasNote(notes, x3EstMarker) {
		t.Fatalf("absent estimated_tokens reported: notes=%v", notes)
	}
}

// TestR521X3AnthropicEstimatedThinkingDedup 流式跨帧聚合：多帧携带增量只报一次
// 响应级总量注记（天然跨帧去重）。
func TestR521X3AnthropicEstimatedThinkingDedup(t *testing.T) {
	notes := x3EstStreamNotes(t,
		[2]string{"message_start", x3EstStart},
		[2]string{"content_block_start", x3EstBlock},
		[2]string{"content_block_delta", x3EstThinkingDelta("20")},
		[2]string{"content_block_delta", x3EstThinkingDelta("20")},
		[2]string{"content_block_delta", x3EstThinkingDelta("20")},
		[2]string{"content_block_stop", x3EstStop},
		[2]string{"message_delta", x3EstDelta},
		[2]string{"message_stop", x3EstEnd},
	)
	n := 0
	for _, note := range notes {
		if strings.Contains(note, x3EstMarker) {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("estimated thinking note count = %d, want 1 (response-level aggregate), notes=%v", n, notes)
	}
	if !x3EstHasNote(notes, "estimated_tokens totaling 60") {
		t.Fatalf("aggregate total wrong, notes=%v", notes)
	}
}

// TestR521X3AnthropicEstimatedThinkingNonStream 非流式：estimated_tokens 仅流式
// thinking_delta 帧携带，非流式响应的 ThinkingBlock 无此键，正常思考响应不误报。
func TestR521X3AnthropicEstimatedThinkingNonStream(t *testing.T) {
	body := `{"id":"msg_01X3Est","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[{"type":"thinking","thinking":"let me think","signature":"sig"},{"type":"text","text":"Hello"}],"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":5}}`
	oc, _ := codec.Outbound("anthropic")
	ld := oc.(codec.LossyResponseDecoder)
	resp, notes, err := ld.DecodeResponseLossy([]byte(body))
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	if x3EstHasNote(notes, x3EstMarker) {
		t.Fatalf("non-stream response falsely reported estimated thinking: notes=%v", notes)
	}
	if resp.StopReason != ir.StopEndTurn {
		t.Fatalf("stop reason changed: %q", resp.StopReason)
	}
}
