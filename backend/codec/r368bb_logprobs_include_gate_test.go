package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// Placement: backend/codec/r368bb_logprobs_include_gate_test.go
// Package:   codec_test
//
// Lane B（W38）：responses 目标的对数概率输出由 include 门控——官方契约
// include:["message.output_text.logprobs"]（SDK 注释 "Include logprobs with
// assistant messages"），top_logprobs 只定候选个数。此前出站只补 top_logprobs
// 档位、不补门控：chat logprobs:true / gemini responseLogprobs:true 的概率意图
// 投到 responses 后上游照样不回 logprobs，意图静默落空且无注记。
// 本测试钉住「显式概率开关跨族投影必须带 include 门控」；对照组覆盖
// 「同族 top-only 不替客户端造键（paramfidelity 锁形状）」「无意图不补」
// 「同族门控不重复」「推理模型采样门禁照旧剥掉」。

func r368bbDecode(t *testing.T, proto, body string) *ir.Request {
	t.Helper()
	in, ok := codec.Inbound(proto)
	if !ok {
		t.Fatalf("inbound codec missing: %s", proto)
	}
	req, err := in.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("DecodeRequest(%s): %v", proto, err)
	}
	return req
}

func r368bbEncodeResponses(t *testing.T, req *ir.Request) (map[string]any, []string) {
	t.Helper()
	out, ok := codec.Outbound(codec.ProtocolResponses)
	if !ok {
		t.Fatal("responses outbound codec missing")
	}
	body, notes, err := out.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy(responses): %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("unmarshal %s: %v", body, err)
	}
	return m, notes
}

func r368bbIncludeCount(m map[string]any, want string) int {
	arr, _ := m["include"].([]any)
	n := 0
	for _, v := range arr {
		if s, ok := v.(string); ok && s == want {
			n++
		}
	}
	return n
}

// TestR368BBLogprobsIntentGatesResponsesInclude 主证：显式概率开关
// （chat logprobs:true / gemini responseLogprobs:true，含只给开关与
// 开关+档位四种形态）投到 responses 必须带 include 门控。修复前 FAIL。
func TestR368BBLogprobsIntentGatesResponsesInclude(t *testing.T) {
	cases := []struct {
		name    string
		proto   string
		body    string
		wantTop float64
	}{
		{
			name:    "chat-switch-and-count",
			proto:   codec.ProtocolChatCompletions,
			body:    `{"model":"gpt-4o","max_tokens":64,"messages":[{"role":"user","content":"hi"}],"logprobs":true,"top_logprobs":3}`,
			wantTop: 3,
		},
		{
			name:    "chat-switch-only",
			proto:   codec.ProtocolChatCompletions,
			body:    `{"model":"gpt-4o","max_tokens":64,"messages":[{"role":"user","content":"hi"}],"logprobs":true}`,
			wantTop: 1,
		},
		{
			name:    "gemini-switch-and-count",
			proto:   codec.ProtocolGemini,
			body:    `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"responseLogprobs":true,"logprobs":4,"maxOutputTokens":64}}`,
			wantTop: 4,
		},
		{
			name:    "gemini-switch-only",
			proto:   codec.ProtocolGemini,
			body:    `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"responseLogprobs":true,"maxOutputTokens":64}}`,
			wantTop: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := r368bbDecode(t, tc.proto, tc.body)
			if req.LogProbs == nil || !*req.LogProbs {
				t.Fatalf("inbound must normalize probability switch to IR.LogProbs=true, got %v", req.LogProbs)
			}
			m, _ := r368bbEncodeResponses(t, req)
			if r368bbIncludeCount(m, "message.output_text.logprobs") != 1 {
				t.Errorf("responses target must gate logprobs output with include entry exactly once, got include=%v", m["include"])
			}
			if top, ok := m["top_logprobs"].(float64); !ok || top != tc.wantTop {
				t.Errorf("top_logprobs = %v, want %v", m["top_logprobs"], tc.wantTop)
			}
		})
	}
}

// TestR368BBTopOnlyKeepsIncludeContract 对照组：同族只给 top_logprobs
// （客户端没经 include 表态，IR.LogProbs=nil）不替客户端补门控——
// paramfidelity 锁钉住的 include 形状原样保留（模型用锁同款 user-model：
// 具名非推理模型会触发 r167 门禁剥掉 reasoning.encrypted_content，
// 那是另一条锁的行为，不在本对照范围）。修复前后均 PASS。
func TestR368BBTopOnlyKeepsIncludeContract(t *testing.T) {
	req := r368bbDecode(t, codec.ProtocolResponses,
		`{"model":"user-model","input":"hi","top_logprobs":5,"include":["reasoning.encrypted_content"]}`)
	if req.LogProbs != nil {
		t.Fatalf("top-only responses request must keep IR.LogProbs=nil, got %v", *req.LogProbs)
	}
	m, _ := r368bbEncodeResponses(t, req)
	inc, _ := m["include"].([]any)
	if len(inc) != 1 || inc[0] != "reasoning.encrypted_content" {
		t.Errorf("top-only roundtrip must keep include exactly [reasoning.encrypted_content], got %v", m["include"])
	}
	if top, ok := m["top_logprobs"].(float64); !ok || top != 5 {
		t.Errorf("top_logprobs = %v, want 5", m["top_logprobs"])
	}

	// 无任何 include 的 top-only 请求同样不造键。
	req2 := r368bbDecode(t, codec.ProtocolResponses, `{"model":"gpt-4o","input":"hi","top_logprobs":5}`)
	m2, _ := r368bbEncodeResponses(t, req2)
	if r368bbIncludeCount(m2, "message.output_text.logprobs") != 0 {
		t.Errorf("top-only without include must not fabricate the gate, got %v", m2["include"])
	}

	// chat 只给 top_logprobs（logprobs 缺席）同口径：IR.LogProbs=nil，不补门控。
	req3 := r368bbDecode(t, codec.ProtocolChatCompletions,
		`{"model":"gpt-4o","max_tokens":64,"messages":[{"role":"user","content":"hi"}],"top_logprobs":5}`)
	m3, _ := r368bbEncodeResponses(t, req3)
	if r368bbIncludeCount(m3, "message.output_text.logprobs") != 0 {
		t.Errorf("chat top-only must not fabricate the gate, got %v", m3["include"])
	}
}

// TestR368BBNoIntentNoGate 对照组：没有概率意图（缺席 / 显式 false /
// anthropic 无此概念）不补门控。修复前后均 PASS。
func TestR368BBNoIntentNoGate(t *testing.T) {
	cases := []struct {
		name  string
		proto string
		body  string
	}{
		{"chat-absent", codec.ProtocolChatCompletions,
			`{"model":"gpt-4o","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`},
		{"chat-explicit-false", codec.ProtocolChatCompletions,
			`{"model":"gpt-4o","max_tokens":64,"messages":[{"role":"user","content":"hi"}],"logprobs":false}`},
		{"anthropic-no-concept", codec.ProtocolAnthropic,
			`{"model":"claude-sonnet-4-5","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := r368bbDecode(t, tc.proto, tc.body)
			m, _ := r368bbEncodeResponses(t, req)
			if r368bbIncludeCount(m, "message.output_text.logprobs") != 0 {
				t.Errorf("no probability intent must not add the gate, got include=%v", m["include"])
			}
		})
	}
}

// TestR368BBSameFamilyGateNotDuplicated 对照组：同族已带门控时原样保留
// 且恰好一次（withIncluded 幂等），调用方 Include 底层数组不被原地改写。
// 修复前后均 PASS。
func TestR368BBSameFamilyGateNotDuplicated(t *testing.T) {
	req := r368bbDecode(t, codec.ProtocolResponses,
		`{"model":"gpt-4o","input":"hi","include":["message.output_text.logprobs"],"top_logprobs":2}`)
	before := append([]string(nil), req.Include...)
	m, _ := r368bbEncodeResponses(t, req)
	if r368bbIncludeCount(m, "message.output_text.logprobs") != 1 {
		t.Errorf("same-family gate must appear exactly once, got %v", m["include"])
	}
	if top, ok := m["top_logprobs"].(float64); !ok || top != 2 {
		t.Errorf("top_logprobs = %v, want 2", m["top_logprobs"])
	}
	if strings.Join(req.Include, ",") != strings.Join(before, ",") {
		t.Errorf("caller Include mutated: before=%v after=%v", before, req.Include)
	}
}

// TestR368BBReasoningGateStillStrips 对照组：OpenAI 推理模型采样门禁
// （r206 锁）照旧在编码前剥掉概率意图——门控不得借尸还魂。修复前后均 PASS。
func TestR368BBReasoningGateStillStrips(t *testing.T) {
	req := r368bbDecode(t, codec.ProtocolChatCompletions,
		`{"model":"gpt-5","max_tokens":64,"messages":[{"role":"user","content":"hi"}],"logprobs":true,"top_logprobs":3}`)
	m, notes := r368bbEncodeResponses(t, req)
	if r368bbIncludeCount(m, "message.output_text.logprobs") != 0 {
		t.Errorf("reasoning model must not carry the logprobs gate, got %v", m["include"])
	}
	if _, has := m["top_logprobs"]; has {
		t.Errorf("reasoning model must not carry top_logprobs, got %v", m["top_logprobs"])
	}
	joined := strings.Join(notes, "\n")
	if !strings.Contains(joined, "logprobs") {
		t.Errorf("expected logprobs drop note on reasoning model, got %v", notes)
	}
}
