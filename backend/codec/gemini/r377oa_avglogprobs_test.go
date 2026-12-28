package gemini

// Placement: backend/codec/gemini/r377oa_avglogprobs_test.go
// Package: gemini (internal)
//
// W41 Lane A：gemini 上游候选 avgLogprobs（官方 Candidate.avgLogprobs，
// Output only 标量均值）此前未建模→json.Unmarshal 静默吞掉。候选只带
// avgLogprobs 而 logprobsResult 缺席/空壳时，连 LogProbsDropNote 都不报：
// 上游真算了对数概率，代理无声丢掉且无注记，与同候选 logprobsResult /
// safetyRatings 都已建模报出的纪律不一致（无注记静默丢弃）。
// 修复：wireCandidate 建模 AvgLogprobs *float64（含 protojson snake_case
// 别名），流式/非流式两路径与明细同候选只计一次。0 是合法均值（概率 1），
// 指针非 nil 即真载荷。以下钉住两路径报出与对照组不误报。

import (
	"strings"
	"testing"
)

func r377oaAnyNote(notes []string, sub string) bool {
	for _, n := range notes {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

func r377oaStreamNotes(t *testing.T, frames ...string) []string {
	t.Helper()
	dec := newStreamDecoder()
	for _, f := range frames {
		if _, err := dec.Feed("", f); err != nil {
			t.Fatalf("Feed: %v", err)
		}
	}
	dec.Finish()
	return dec.Notes()
}

// 非流式：候选只带 avgLogprobs（logprobsResult 缺席）→ 注记报出。
func TestR377OAAvgOnlyNotedNonStreaming(t *testing.T) {
	body := []byte(`{"candidates":[{"index":0,"content":{"parts":[{"text":"hi"}]},` +
		`"avgLogprobs":-0.87,"finishReason":"STOP"}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":1}}`)
	_, notes, err := DecodeResponseLossy(body)
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	if !r377oaAnyNote(notes, "1 logprobs payload") {
		t.Errorf("avgLogprobs-only candidate dropped silently: %v", notes)
	}
}

// 流式：候选只带 avgLogprobs → Notes() 报出（规则 b 两路径同报）。
func TestR377OAAvgOnlyNotedStreaming(t *testing.T) {
	notes := r377oaStreamNotes(t,
		`{"candidates":[{"index":0,"content":{"parts":[{"text":"hi"}]},`+
			`"avgLogprobs":-0.87,"finishReason":"STOP"}],"usageMetadata":{"candidatesTokenCount":1}}`)
	if !r377oaAnyNote(notes, "1 logprobs payload") {
		t.Errorf("avgLogprobs-only stream candidate dropped silently: %v", notes)
	}
}

// 显式 0 是合法均值（概率 1）：指针非 nil 即载荷，不得被零值判据漏掉。
func TestR377OAAvgZeroCounted(t *testing.T) {
	body := []byte(`{"candidates":[{"index":0,"content":{"parts":[{"text":"hi"}]},` +
		`"avgLogprobs":0,"finishReason":"STOP"}]}`)
	_, notes, err := DecodeResponseLossy(body)
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	if !r377oaAnyNote(notes, "1 logprobs payload") {
		t.Errorf("explicit avgLogprobs=0 must count as payload: %v", notes)
	}
	sn := r377oaStreamNotes(t,
		`{"candidates":[{"index":0,"content":{"parts":[{"text":"hi"}]},"avgLogprobs":0,"finishReason":"STOP"}]}`)
	if !r377oaAnyNote(sn, "1 logprobs payload") {
		t.Errorf("explicit avgLogprobs=0 stream must count as payload: %v", sn)
	}
}

// 均值与明细同候选：只计一次（按候选计路数，不按字段数翻倍）。
func TestR377OAAvgWithDetailCountsOnce(t *testing.T) {
	body := []byte(`{"candidates":[{"index":0,"content":{"parts":[{"text":"hi"}]},` +
		`"avgLogprobs":-0.2,"logprobsResult":{"chosenCandidates":[{"token":"hi","logProbability":-0.2}]},` +
		`"finishReason":"STOP"}]}`)
	_, notes, err := DecodeResponseLossy(body)
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	if !r377oaAnyNote(notes, "1 logprobs payload") || r377oaAnyNote(notes, "2 logprobs payload") {
		t.Errorf("avg + detail on one candidate must count once: %v", notes)
	}
}

// protojson snake_case 别名 avg_logprobs 同样收下（与 finish_reason 等同款）。
func TestR377OAAvgSnakeAlias(t *testing.T) {
	body := []byte(`{"candidates":[{"index":0,"content":{"parts":[{"text":"hi"}]},` +
		`"avg_logprobs":-1.5,"finish_reason":"STOP"}]}`)
	_, notes, err := DecodeResponseLossy(body)
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	if !r377oaAnyNote(notes, "1 logprobs payload") {
		t.Errorf("snake_case avg_logprobs not collected: %v", notes)
	}
}

// 对照组：两键皆缺席 / 明细空壳且无均值 → 不报（假阳性与漏报同样是缺口）。
func TestR377OAControlAbsentStaysClean(t *testing.T) {
	for _, body := range []string{
		`{"candidates":[{"index":0,"content":{"parts":[{"text":"hi"}]},"finishReason":"STOP"}]}`,
		`{"candidates":[{"index":0,"content":{"parts":[{"text":"hi"}]},"logprobsResult":{},"finishReason":"STOP"}]}`,
		`{"candidates":[{"index":0,"content":{"parts":[{"text":"hi"}]},"avgLogprobs":null,"finishReason":"STOP"}]}`,
	} {
		_, notes, err := DecodeResponseLossy([]byte(body))
		if err != nil {
			t.Fatalf("DecodeResponseLossy: %v", err)
		}
		if r377oaAnyNote(notes, "logprobs") {
			t.Errorf("no real payload must stay clean: body=%s notes=%v", body, notes)
		}
	}
	sn := r377oaStreamNotes(t,
		`{"candidates":[{"index":0,"content":{"parts":[{"text":"hi"}]},"logprobsResult":{},"finishReason":"STOP"}]}`)
	if r377oaAnyNote(sn, "logprobs") {
		t.Errorf("empty-shell stream must stay clean: %v", sn)
	}
}

// 对照组：index>0 候选的 avgLogprobs 不计（只处理承载候选，与明细同口径）。
func TestR377OAControlExtraCandidateNotCounted(t *testing.T) {
	body := []byte(`{"candidates":[` +
		`{"index":0,"content":{"parts":[{"text":"a"}]},"finishReason":"STOP"},` +
		`{"index":1,"content":{"parts":[{"text":"b"}]},"avgLogprobs":-0.5}]}`)
	_, notes, err := DecodeResponseLossy(body)
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	if r377oaAnyNote(notes, "logprobs") {
		t.Errorf("extra candidate avgLogprobs must not count: %v", notes)
	}
}
