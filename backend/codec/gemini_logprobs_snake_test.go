package codec_test

// Placement: backend/codec/gemini_logprobs_snake_test.go
// Package: codec_test
//
// gemini 响应侧 Candidate.logprobsResult（官方 google-genai types.py
// Candidate.logprobs_result，Output only）承载逐 token 对数概率明细
// LogprobsResult{chosen_candidates, top_candidates, log_probability_sum}。
// IR 响应模型没有逐 token 概率槽位，既定纪律是探测真载荷并按候选计数经
// LogProbsDropNote 报出（与 chat/responses 同款）。wireCandidate 已建模
// logprobsResult 键、hasGeminiLogProbsPayload 已载荷感知，但二者只认
// camelCase 形态：
//
//   - 外层蛇形别名 logprobs_result 未在 wireCandidate.UnmarshalJSON 归一
//     （同候选的 finish_reason / safety_ratings / avg_logprobs 都已归一），
//     全蛇形响应里该键被 json.Unmarshal 静默吞掉，LogprobsResult 恒 nil。
//   - 内层判据 hasGeminiLogProbsPayload 只解 topCandidates / chosenCandidates /
//     logProbabilitySum，不认 google-genai 的蛇形内层 top_candidates /
//     chosen_candidates / log_probability_sum（SDK convert_to_dict 递归漏传
//     convert_keys 产出的「顶层 camel、内层 snake」混合 wire 形态即属此类）。
//
// 两种形态下上游真算了对数概率，代理却无声丢掉且无任何注记——字段已建模但
// 解码判据不接受上游规范 wire 形态导致静默丢失（误报与漏报同为缺口）。
// 以下钉住：外层蛇形、内层蛇形、混合形态在流式与非流式两路径都报出（规则 b），
// 真载荷仍报、空壳（蛇形空数组/空对象）不误报（规则 a），camelCase 既有行为
// 与 avgLogprobs 蛇形别名不受影响（加性修复）。

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

const r479j3cNoteSub = "logprobs payload"

func r479j3cHasNote(notes []string, sub string) bool {
	for _, n := range notes {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

func r479j3cNonStream(t *testing.T, body string) (*ir.Response, []string) {
	t.Helper()
	oc, ok := codec.Outbound("gemini")
	if !ok {
		t.Fatal("gemini outbound missing")
	}
	ld, ok := oc.(codec.LossyResponseDecoder)
	if !ok {
		t.Fatal("gemini outbound does not implement LossyResponseDecoder")
	}
	resp, notes, err := ld.DecodeResponseLossy([]byte(body))
	if err != nil {
		t.Fatalf("gemini DecodeResponseLossy: %v", err)
	}
	return resp, notes
}

func r479j3cStreamNotes(t *testing.T, frames ...string) []string {
	t.Helper()
	oc, ok := codec.Outbound("gemini")
	if !ok {
		t.Fatal("gemini outbound missing")
	}
	dec := oc.NewStreamDecoder()
	for _, f := range frames {
		if _, err := dec.Feed("", f); err != nil {
			t.Fatalf("gemini stream Feed: %v", err)
		}
	}
	dec.Finish()
	if sn, ok := dec.(interface{ Notes() []string }); ok {
		return sn.Notes()
	}
	t.Fatal("gemini stream decoder does not expose Notes()")
	return nil
}

// 全蛇形：外层 logprobs_result + 内层 chosen_candidates 真载荷 → 非流式报出。
func TestR479J3CSnakeOuterNonStream(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"hi"}]},` +
		`"finish_reason":"STOP","logprobs_result":{"chosen_candidates":[{"token":"hi","log_probability":-0.2}]}}],` +
		`"usage_metadata":{"prompt_token_count":5,"candidates_token_count":1}}`
	resp, notes := r479j3cNonStream(t, body)
	if !r479j3cHasNote(notes, "1 "+r479j3cNoteSub) {
		t.Fatalf("全蛇形 logprobs_result 真载荷静默丢弃无注记：%v", notes)
	}
	if len(resp.Content) == 0 {
		t.Errorf("正文解码被破坏：%+v", resp)
	}
}

// 全蛇形：流式同报（规则 b）。
func TestR479J3CSnakeOuterStream(t *testing.T) {
	notes := r479j3cStreamNotes(t,
		`{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"hi"}]},`+
			`"finish_reason":"STOP","logprobs_result":{"chosen_candidates":[{"token":"hi","log_probability":-0.2}]}}],`+
			`"usage_metadata":{"candidates_token_count":1}}`)
	if !r479j3cHasNote(notes, "1 "+r479j3cNoteSub) {
		t.Fatalf("全蛇形流式 logprobs_result 真载荷静默丢弃无注记：%v", notes)
	}
}

// 混合形态：外层 camel logprobsResult + 内层蛇形 chosen_candidates（SDK
// convert_to_dict 顶层 camel、内层 snake 的实际 wire 形态）→ 非流式报出。
func TestR479J3CSnakeInnerMixedNonStream(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"hi"}]},` +
		`"finishReason":"STOP","logprobsResult":{"chosen_candidates":[{"token":"hi","log_probability":-0.2}]}}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":1}}`
	_, notes := r479j3cNonStream(t, body)
	if !r479j3cHasNote(notes, "1 "+r479j3cNoteSub) {
		t.Fatalf("混合形态内层蛇形 chosen_candidates 真载荷静默丢弃无注记：%v", notes)
	}
}

// 混合形态：流式同报（规则 b）。
func TestR479J3CSnakeInnerMixedStream(t *testing.T) {
	notes := r479j3cStreamNotes(t,
		`{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"hi"}]},`+
			`"finishReason":"STOP","logprobsResult":{"chosen_candidates":[{"token":"hi","log_probability":-0.2}]}}],`+
			`"usageMetadata":{"candidatesTokenCount":1}}`)
	if !r479j3cHasNote(notes, "1 "+r479j3cNoteSub) {
		t.Fatalf("混合形态流式内层蛇形真载荷静默丢弃无注记：%v", notes)
	}
}

// 内层蛇形 top_candidates（chosen_candidates 缺席）真载荷 → 报出（任一数组有载荷即算）。
func TestR479J3CSnakeTopCandidates(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"hi"}]},` +
		`"finishReason":"STOP","logprobsResult":{"top_candidates":[{"candidates":[{"token":"h","log_probability":-0.1}]}]}}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":1}}`
	_, notes := r479j3cNonStream(t, body)
	if !r479j3cHasNote(notes, "1 "+r479j3cNoteSub) {
		t.Fatalf("内层蛇形 top_candidates 真载荷静默丢弃无注记：%v", notes)
	}
	sn := r479j3cStreamNotes(t,
		`{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"hi"}]},`+
			`"finishReason":"STOP","logprobsResult":{"top_candidates":[{"candidates":[{"token":"h","log_probability":-0.1}]}]}}],`+
			`"usageMetadata":{"candidatesTokenCount":1}}`)
	if !r479j3cHasNote(sn, "1 "+r479j3cNoteSub) {
		t.Fatalf("内层蛇形 top_candidates 流式真载荷静默丢弃无注记：%v", sn)
	}
}

// 内层蛇形仅 log_probability_sum 标量（数组缺席）→ 报出（上游确实算了概率）；
// 显式 0 也是合法标量，要报。
func TestR479J3CSnakeSumOnly(t *testing.T) {
	for _, sum := range []string{"-1.5", "0"} {
		body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"hi"}]},` +
			`"finishReason":"STOP","logprobsResult":{"log_probability_sum":` + sum + `}}],` +
			`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":1}}`
		_, notes := r479j3cNonStream(t, body)
		if !r479j3cHasNote(notes, "1 "+r479j3cNoteSub) {
			t.Fatalf("内层蛇形 log_probability_sum=%s 真载荷静默丢弃无注记：%v", sum, notes)
		}
	}
}

// 对照组：camelCase 真载荷既有行为不变（加性修复，pre/post 均 PASS）。
func TestR479J3CCamelStillWorks(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"hi"}]},` +
		`"finishReason":"STOP","logprobsResult":{"chosenCandidates":[{"token":"hi","logProbability":-0.2}]}}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":1}}`
	_, notes := r479j3cNonStream(t, body)
	if !r479j3cHasNote(notes, "1 "+r479j3cNoteSub) {
		t.Errorf("camelCase 真载荷既有行为被破坏：%v", notes)
	}
}

// 对照组：avgLogprobs 蛇形别名既有行为不受影响（同候选兄弟字段，pre/post 均 PASS）。
func TestR479J3CAvgSnakeUnaffected(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"hi"}]},` +
		`"finish_reason":"STOP","avg_logprobs":-0.87}],` +
		`"usage_metadata":{"prompt_token_count":5,"candidates_token_count":1}}`
	_, notes := r479j3cNonStream(t, body)
	if !r479j3cHasNote(notes, "1 "+r479j3cNoteSub) {
		t.Errorf("avg_logprobs 蛇形别名既有行为被破坏：%v", notes)
	}
}

// 对照组：蛇形空壳（空数组 / 空对象）不误报（规则 a，pre/post 均 PASS）。
func TestR479J3CSnakeEmptyShellClean(t *testing.T) {
	for _, payload := range []string{
		`{}`,
		`{"top_candidates":[],"chosen_candidates":[]}`,
		`{"chosen_candidates":[]}`,
		`{"top_candidates":[]}`,
	} {
		body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"hi"}]},` +
			`"finishReason":"STOP","logprobs_result":` + payload + `}],` +
			`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":1}}`
		_, notes := r479j3cNonStream(t, body)
		if r479j3cHasNote(notes, r479j3cNoteSub) {
			t.Errorf("蛇形空壳 %s 被误报：%v", payload, notes)
		}
		sn := r479j3cStreamNotes(t,
			`{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"hi"}]},`+
				`"finishReason":"STOP","logprobs_result":`+payload+`}],`+
				`"usageMetadata":{"candidatesTokenCount":1}}`)
		if r479j3cHasNote(sn, r479j3cNoteSub) {
			t.Errorf("蛇形空壳流式 %s 被误报：%v", payload, sn)
		}
	}
}

// 对照组：混合形态空壳（camel 外层 + 蛇形空数组内层）不误报（规则 a）。
func TestR479J3CMixedEmptyShellClean(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"hi"}]},` +
		`"finishReason":"STOP","logprobsResult":{"top_candidates":[],"chosen_candidates":[]}}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":1}}`
	_, notes := r479j3cNonStream(t, body)
	if r479j3cHasNote(notes, r479j3cNoteSub) {
		t.Errorf("混合形态蛇形空壳被误报：%v", notes)
	}
}

// 对照组：logprobs 缺席 / null 不误报（pre/post 均 PASS）。
func TestR479J3CAbsentNullClean(t *testing.T) {
	for _, body := range []string{
		`{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"hi"}]},"finishReason":"STOP"}]}`,
		`{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"hi"}]},"finishReason":"STOP","logprobs_result":null}]}`,
		`{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"hi"}]},"finishReason":"STOP","logprobsResult":null}]}`,
	} {
		_, notes := r479j3cNonStream(t, body)
		if r479j3cHasNote(notes, r479j3cNoteSub) {
			t.Errorf("缺席/null 被误报：body=%s notes=%v", body, notes)
		}
	}
}
