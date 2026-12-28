package codec_test

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// Placement: backend/codec/r341ka_responses_include_logprobs_test.go
// Package:   codec_test
//
// Lane A（W29）：responses 客户端经 include:["message.output_text.logprobs"]
// 表达「要逐 token 概率」（本协议没有独立 logprobs 布尔键，include 项即开关）。
// 此前入站只把 include 原样收进 IR、不归一 LogProbs，跨族投到 chat/gemini 时
// include 整块被丢、目标明明支持 logprobs 却拿不到开关，概率意图静默落空。
// 本测试钉住「include-logprobs 归一成 IR.LogProbs 并跨族保住开关」，对照组
// 覆盖「无 include 不表态」「top_logprobs 既有路径不受影响」「同族 include 保留」。

func r341kaDecodeResponses(t *testing.T, body string) *ir.Request {
	t.Helper()
	in, ok := codec.Inbound(codec.ProtocolResponses)
	if !ok {
		t.Fatal("responses inbound codec missing")
	}
	req, err := in.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	return req
}

func r341kaEncodeTo(t *testing.T, proto string, req *ir.Request) map[string]any {
	t.Helper()
	out, ok := codec.Outbound(proto)
	if !ok {
		t.Fatalf("outbound codec missing: %s", proto)
	}
	body, _, err := out.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy(%s): %v", proto, err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return m
}

// TestR341KAResponsesIncludeLogprobsToChat 主证：include-logprobs（无
// top_logprobs）投到 chat 必须开 logprobs:true。修复前 FAIL，修复后 PASS。
func TestR341KAResponsesIncludeLogprobsToChat(t *testing.T) {
	req := r341kaDecodeResponses(t, `{"model":"gpt-4o","input":"hi","include":["message.output_text.logprobs"]}`)
	if req.LogProbs == nil || !*req.LogProbs {
		t.Errorf("include-logprobs must normalize to IR.LogProbs=true, got %v", req.LogProbs)
	}
	m := r341kaEncodeTo(t, codec.ProtocolChatCompletions, req)
	if on, ok := m["logprobs"].(bool); !ok || !on {
		t.Errorf("chat target must enable logprobs:true, got %v", m["logprobs"])
	}
}

// TestR341KAResponsesIncludeLogprobsToGemini 主证：include-logprobs 投到
// gemini 必须开 generationConfig.responseLogprobs:true。修复前 FAIL，修复后 PASS。
func TestR341KAResponsesIncludeLogprobsToGemini(t *testing.T) {
	req := r341kaDecodeResponses(t, `{"model":"gemini-2.5-flash","input":"hi","include":["message.output_text.logprobs"]}`)
	if req.LogProbs == nil || !*req.LogProbs {
		t.Errorf("include-logprobs must normalize to IR.LogProbs=true, got %v", req.LogProbs)
	}
	m := r341kaEncodeTo(t, codec.ProtocolGemini, req)
	cfg, _ := m["generationConfig"].(map[string]any)
	if cfg == nil {
		t.Fatalf("gemini body missing generationConfig: %v", m)
	}
	if on, ok := cfg["responseLogprobs"].(bool); !ok || !on {
		t.Errorf("gemini target must enable responseLogprobs:true, got %v", cfg["responseLogprobs"])
	}
}

// TestR341KAResponsesNoIncludeNoLogprobs 对照组：没有 include-logprobs 时
// 不得替客户端开 logprobs。修复前后均 PASS。
func TestR341KAResponsesNoIncludeNoLogprobs(t *testing.T) {
	req := r341kaDecodeResponses(t, `{"model":"gpt-4o","input":"hi"}`)
	if req.LogProbs != nil {
		t.Errorf("no logprobs intent must leave IR.LogProbs nil, got %v", *req.LogProbs)
	}
	m := r341kaEncodeTo(t, codec.ProtocolChatCompletions, req)
	if _, ok := m["logprobs"]; ok {
		t.Errorf("chat target must not invent logprobs, got %v", m["logprobs"])
	}
}

// TestR341KAResponsesTopLogprobsPathStillWorks 对照组：既有的 top_logprobs
// 跨族路径（responses top_logprobs → chat logprobs:true 回填）不受影响。
// 修复前后均 PASS。
func TestR341KAResponsesTopLogprobsPathStillWorks(t *testing.T) {
	req := r341kaDecodeResponses(t, `{"model":"gpt-4o","input":"hi","top_logprobs":5}`)
	m := r341kaEncodeTo(t, codec.ProtocolChatCompletions, req)
	if on, ok := m["logprobs"].(bool); !ok || !on {
		t.Errorf("top_logprobs path must still enable logprobs:true, got %v", m["logprobs"])
	}
	if top, ok := m["top_logprobs"].(float64); !ok || top != 5 {
		t.Errorf("top_logprobs must survive, got %v", m["top_logprobs"])
	}
}

// TestR341KAResponsesIncludeLogprobsSameFamilyPreserved 对照组：同族
// responses 回写时客户端的 include 项原样保留。修复前后均 PASS。
func TestR341KAResponsesIncludeLogprobsSameFamilyPreserved(t *testing.T) {
	req := r341kaDecodeResponses(t, `{"model":"gpt-4o","input":"hi","include":["message.output_text.logprobs"]}`)
	m := r341kaEncodeTo(t, codec.ProtocolResponses, req)
	arr, _ := m["include"].([]any)
	found := false
	for _, v := range arr {
		if s, ok := v.(string); ok && s == "message.output_text.logprobs" {
			found = true
		}
	}
	if !found {
		t.Errorf("same-family responses must preserve client include entry, got %v", m["include"])
	}
}
