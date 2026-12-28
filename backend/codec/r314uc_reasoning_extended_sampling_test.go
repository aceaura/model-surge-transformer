// Placement: backend/codec/r314uc_reasoning_extended_sampling_test.go
// Package:   codec_test
//
// R314UC (W20 Lane C): OpenAI 推理模型（o1/o3/o4 系、gpt-5/gpt-6 系）在推理开启时
// 除 temperature/top_p/logprobs/top_logprobs 外，Chat Completions 还拒收
// presence_penalty、frequency_penalty、seed、n>1、stop（上游 400 Unsupported
// parameter）。旧整形只剥前四个，后五个原样上线 → 整个请求 400。
// 修复：同一推理门控下补剥这五个（n:1 惰性值保留；effort=none 放开沿用早退；
// Responses 目标无这些槽位，不在此列）。依据 Azure OpenAI reasoning unsupported
// 列表与 TrueFoundry AI Gateway 同款丢弃清单。
package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r314ucReq(model string) *ir.Request {
	t := 0.7
	p := 0.9
	pp := 0.5
	fp := -0.3
	seed := 42
	n := 3
	return &ir.Request{
		Model: model, MaxTokens: 2048,
		Temperature: &t, TopP: &p,
		PresencePenalty: &pp, FrequencyPenalty: &fp,
		Seed: &seed, Candidates: &n,
		StopSequences: []string{"END", "STOP"},
		Messages:      []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
	}
}

func r314ucEncodeTo(t *testing.T, target string, req *ir.Request) (map[string]any, []string) {
	t.Helper()
	out, ok := codec.Outbound(target)
	if !ok {
		t.Fatalf("no outbound %s", target)
	}
	orig := req.Clone()
	body, notes, err := out.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy %s: %v", target, err)
	}
	if (req.PresencePenalty == nil) != (orig.PresencePenalty == nil) ||
		(req.FrequencyPenalty == nil) != (orig.FrequencyPenalty == nil) ||
		(req.Seed == nil) != (orig.Seed == nil) ||
		(req.Candidates == nil) != (orig.Candidates == nil) ||
		len(req.StopSequences) != len(orig.StopSequences) {
		t.Fatalf("caller IR extended sampling fields mutated")
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	return m, notes
}

func r314ucAllAbsent(m map[string]any, keys ...string) bool {
	for _, k := range keys {
		if _, ok := m[k]; ok {
			return false
		}
	}
	return true
}

// TestR314UCReasoningChatStripsExtendedSampling 锁定：推理开启（显式或默认）时
// Chat Completions 线格式不得携带 presence_penalty/frequency_penalty/seed/n>1/stop，
// 且每个丢弃都有注记。
func TestR314UCReasoningChatStripsExtendedSampling(t *testing.T) {
	keys := []string{"temperature", "top_p", "presence_penalty", "frequency_penalty", "seed", "n", "stop"}
	dropNotes := []string{"dropped presence_penalty", "dropped frequency_penalty", "dropped seed", "dropped n", "dropped stop"}
	for _, model := range []string{"o3", "o4-mini", "gpt-5", "gpt-5.2-pro"} {
		// 显式推理开启。
		req := r314ucReq(model)
		req.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Effort: "medium"}
		m, notes := r314ucEncodeTo(t, codec.ProtocolChatCompletions, req)
		if !r314ucAllAbsent(m, keys...) {
			t.Errorf("%s explicit effort: rejected sampling params still on wire: %v", model, m)
		}
		joined := strings.Join(notes, "\n")
		for _, want := range dropNotes {
			if !strings.Contains(joined, want) {
				t.Errorf("%s explicit effort: missing note %q, got %v", model, want, notes)
			}
		}
	}
	// 未表态思考：默认仍推理的模型同样剥离。
	for _, model := range []string{"o3", "gpt-5"} {
		req := r314ucReq(model)
		m, _ := r314ucEncodeTo(t, codec.ProtocolChatCompletions, req)
		if !r314ucAllAbsent(m, keys...) {
			t.Errorf("%s default effort: rejected sampling params still on wire: %v", model, m)
		}
	}
}

// TestR314UCReasoningEffortNoneKeepsExtended 是正向对照：gpt-5.x 非 pro 在
// effort=none（显式关闭或省略默认 none）时恢复接受这些参数，不得误剥。
func TestR314UCReasoningEffortNoneKeepsExtended(t *testing.T) {
	keys := []string{"presence_penalty", "frequency_penalty", "seed", "n", "stop"}
	// 显式关闭推理。
	req := r314ucReq("gpt-5.1")
	req.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOff()}
	m, _ := r314ucEncodeTo(t, codec.ProtocolChatCompletions, req)
	for _, k := range keys {
		if _, ok := m[k]; !ok {
			t.Errorf("gpt-5.1 effort=none: %s should be kept, wire=%v", k, m)
		}
	}
	// 省略 effort：gpt-5.1 默认 none，同样保留。
	req2 := r314ucReq("gpt-5.1")
	m2, _ := r314ucEncodeTo(t, codec.ProtocolChatCompletions, req2)
	for _, k := range keys {
		if _, ok := m2[k]; !ok {
			t.Errorf("gpt-5.1 omitted effort (default none): %s should be kept, wire=%v", k, m2)
		}
	}
}

// TestR314UCNonReasoningKeepsExtended 是正向对照：非推理模型不受本整形影响。
func TestR314UCNonReasoningKeepsExtended(t *testing.T) {
	req := r314ucReq("gpt-4o")
	m, _ := r314ucEncodeTo(t, codec.ProtocolChatCompletions, req)
	for _, k := range []string{"temperature", "top_p", "presence_penalty", "frequency_penalty", "seed", "n", "stop"} {
		if _, ok := m[k]; !ok {
			t.Errorf("gpt-4o: %s should be kept, wire=%v", k, m)
		}
	}
}

// TestR314UCReasoningN1InertKept 是正向对照：n=1 是惰性默认值，推理模型也接受，
// 不得丢弃（TrueFoundry：n:1 never changes anything）。
func TestR314UCReasoningN1InertKept(t *testing.T) {
	req := r314ucReq("o3")
	one := 1
	req.Candidates = &one
	req.PresencePenalty = nil
	req.FrequencyPenalty = nil
	req.Seed = nil
	req.StopSequences = nil
	req.Temperature = nil
	req.TopP = nil
	m, _ := r314ucEncodeTo(t, codec.ProtocolChatCompletions, req)
	if n, ok := m["n"]; !ok || n != float64(1) {
		t.Errorf("o3: inert n=1 should be kept, wire=%v", m)
	}
}

// TestR314UCResponsesTargetExtendedUntouched 是范围对照：Responses 目标没有
// 这些参数的线格式槽位（DescribeLossy 已按能力报不支持），推理采样门控不得
// 越界代剥——即不得出现门控特有的 "rejects sampling parameters" 措辞。
func TestR314UCResponsesTargetExtendedUntouched(t *testing.T) {
	req := r314ucReq("o3")
	req.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Effort: "medium"}
	_, notes := r314ucEncodeTo(t, codec.ProtocolResponses, req)
	for _, note := range notes {
		if !strings.Contains(note, "rejects sampling parameters") {
			continue
		}
		for _, field := range []string{"presence_penalty", "frequency_penalty", "seed", "n", "stop"} {
			if strings.HasPrefix(note, "dropped "+field+" (") {
				t.Errorf("responses target: reasoning sampling gate must not strip %s (no wire slot; DescribeLossy owns that note): %s", field, note)
			}
		}
	}
}

// TestR314UCAnthropicStopToReasoningChatDropped 锁定真实转换路径：Anthropic 入站
// stop_sequences + temperature → Chat Completions 出站 gpt-5，线格式不得携带
// 推理模型拒收的 stop / temperature。
func TestR314UCAnthropicStopToReasoningChatDropped(t *testing.T) {
	ic, ok := codec.Inbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("anthropic inbound missing")
	}
	req, err := ic.DecodeRequest([]byte(`{"model":"gpt-5","max_tokens":1024,"messages":[{"role":"user","content":"hi"}],"stop_sequences":["END"],"temperature":0.7}`))
	if err != nil {
		t.Fatalf("anthropic DecodeRequest: %v", err)
	}
	m, notes := r314ucEncodeTo(t, codec.ProtocolChatCompletions, req)
	if !r314ucAllAbsent(m, "stop", "temperature") {
		t.Errorf("anthropic->chat gpt-5: rejected params still on wire: %v", m)
	}
	if !strings.Contains(strings.Join(notes, "\n"), "dropped stop") {
		t.Errorf("missing stop drop note: %v", notes)
	}
}
