// Placement: backend/codec/r344ja_logit_bias_reasoning_test.go
// Package:   codec_test
//
// R344JA (W30 Lane A): OpenAI 推理模型（o1/o3/o4 系、gpt-5/gpt-6 系）在推理开启时
// Chat Completions 拒收 logit_bias（上游 400 Unsupported parameter），与
// presence_penalty/frequency_penalty/seed/n>1/stop 同列。R314UC 已补剥后五个，
// 但 logit_bias 被漏掉：shapeOpenAIReasoningSampling 的 chat 分支不剥它，
// encode_request 无条件 w.LogitBias = req.LogitBias，于是 logit_bias 原样上线 →
// 整个请求 400。依据 Microsoft Agent Framework OpenAIReasoningChatOptions
// （logit_bias: None 标注为推理模型不支持）与 TrueFoundry AI Gateway 丢弃清单
// （明确列 logit_bias）。修复：同一推理门控 chat 分支补剥 logit_bias 并报注记。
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

func r344jaReq(model string) *ir.Request {
	return &ir.Request{
		Model:     model,
		MaxTokens: 2048,
		LogitBias: map[string]float64{"50256": -100, "1234": 25},
		Messages:  []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
	}
}

func r344jaEncodeTo(t *testing.T, target string, req *ir.Request) (map[string]any, []string) {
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
	if (req.LogitBias == nil) != (orig.LogitBias == nil) || len(req.LogitBias) != len(orig.LogitBias) {
		t.Fatalf("caller IR logit_bias mutated by encode")
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	return m, notes
}

// TestR344JAReasoningChatStripsLogitBias 锁定：推理开启（显式或默认）时
// Chat Completions 线格式不得携带 logit_bias，且丢弃有注记。
func TestR344JAReasoningChatStripsLogitBias(t *testing.T) {
	for _, model := range []string{"o3", "o4-mini", "gpt-5", "gpt-5.2-pro"} {
		req := r344jaReq(model)
		req.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Effort: "medium"}
		m, notes := r344jaEncodeTo(t, codec.ProtocolChatCompletions, req)
		if _, ok := m["logit_bias"]; ok {
			t.Errorf("%s explicit effort: logit_bias still on wire (upstream 400): %v", model, m)
		}
		if !strings.Contains(strings.Join(notes, "\n"), "dropped logit_bias") {
			t.Errorf("%s explicit effort: missing logit_bias drop note, got %v", model, notes)
		}
	}
	// 未表态思考：默认仍推理的模型同样剥离。
	for _, model := range []string{"o3", "gpt-5"} {
		req := r344jaReq(model)
		m, _ := r344jaEncodeTo(t, codec.ProtocolChatCompletions, req)
		if _, ok := m["logit_bias"]; ok {
			t.Errorf("%s default effort: logit_bias still on wire: %v", model, m)
		}
	}
}

// TestR344JAReasoningEffortNoneKeepsLogitBias 是正向对照：gpt-5.x 非 pro 在
// effort=none（显式关闭或省略默认 none）时恢复接受 logit_bias，不得误剥。
func TestR344JAReasoningEffortNoneKeepsLogitBias(t *testing.T) {
	req := r344jaReq("gpt-5.1")
	req.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOff()}
	m, _ := r344jaEncodeTo(t, codec.ProtocolChatCompletions, req)
	if _, ok := m["logit_bias"]; !ok {
		t.Errorf("gpt-5.1 effort=none: logit_bias should be kept, wire=%v", m)
	}
	req2 := r344jaReq("gpt-5.1")
	m2, _ := r344jaEncodeTo(t, codec.ProtocolChatCompletions, req2)
	if _, ok := m2["logit_bias"]; !ok {
		t.Errorf("gpt-5.1 omitted effort (default none): logit_bias should be kept, wire=%v", m2)
	}
}

// TestR344JANonReasoningKeepsLogitBias 是正向对照：非推理模型不受本整形影响。
func TestR344JANonReasoningKeepsLogitBias(t *testing.T) {
	req := r344jaReq("gpt-4o")
	m, _ := r344jaEncodeTo(t, codec.ProtocolChatCompletions, req)
	lb, ok := m["logit_bias"]
	if !ok {
		t.Fatalf("gpt-4o: logit_bias should be kept, wire=%v", m)
	}
	bias, ok := lb.(map[string]any)
	if !ok || bias["50256"] != float64(-100) || bias["1234"] != float64(25) {
		t.Errorf("gpt-4o: logit_bias values rewritten: %v", lb)
	}
}

// TestR344JAReasoningResponsesLogitBiasGateScope 是范围对照：Responses 目标没有
// logit_bias 线格式槽位（DescribeLossy 已按能力报不支持），推理采样门控不得
// 越界代剥——即不得出现门控特有的 "rejects sampling parameters" 措辞的 logit_bias 注记。
func TestR344JAReasoningResponsesLogitBiasGateScope(t *testing.T) {
	req := r344jaReq("o3")
	req.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Effort: "medium"}
	_, notes := r344jaEncodeTo(t, codec.ProtocolResponses, req)
	for _, note := range notes {
		if strings.HasPrefix(note, "dropped logit_bias (") && strings.Contains(note, "rejects sampling parameters") {
			t.Errorf("responses target: reasoning sampling gate must not strip logit_bias (no wire slot; DescribeLossy owns that note): %s", note)
		}
	}
}

// TestR344JAChatInboundToReasoningChatStripsLogitBias 锁定真实转换路径：
// Chat 入站带 logit_bias → Chat 出站 o3（同族），线格式不得携带推理模型拒收的 logit_bias。
func TestR344JAChatInboundToReasoningChatStripsLogitBias(t *testing.T) {
	ic, ok := codec.Inbound(codec.ProtocolChatCompletions)
	if !ok {
		t.Fatal("chat inbound missing")
	}
	req, err := ic.DecodeRequest([]byte(`{"model":"o3","max_tokens":1024,"messages":[{"role":"user","content":"hi"}],"logit_bias":{"50256":-100}}`))
	if err != nil {
		t.Fatalf("chat DecodeRequest: %v", err)
	}
	m, notes := r344jaEncodeTo(t, codec.ProtocolChatCompletions, req)
	if _, ok := m["logit_bias"]; ok {
		t.Errorf("chat->chat o3: logit_bias still on wire: %v", m)
	}
	if !strings.Contains(strings.Join(notes, "\n"), "dropped logit_bias") {
		t.Errorf("missing logit_bias drop note: %v", notes)
	}
}
