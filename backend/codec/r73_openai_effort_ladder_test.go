package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r73WireEffort(t *testing.T, proto string, req *ir.Request) (string, map[string]any, []string) {
	t.Helper()
	out, _ := codec.Outbound(proto)
	b, notes, err := out.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if proto == codec.ProtocolResponses {
		r, _ := m["reasoning"].(map[string]any)
		if r == nil {
			return "", m, notes
		}
		s, _ := r["effort"].(string)
		return s, m, notes
	}
	s, _ := m["reasoning_effort"].(string)
	return s, m, notes
}

func TestR73AlwaysReasoningModelsRewriteNoneToLow(t *testing.T) {
	for _, proto := range []string{codec.ProtocolChatCompletions, codec.ProtocolResponses} {
		for _, model := range []string{"o1", "o3", "o4-mini", "gpt-5-pro", "gpt-5.2-pro", "gpt-6"} {
			req := r67BaseReq(model)
			req.ResponseFormat = nil
			req.MaxTokens = 4096
			req.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOff()}
			eff, _, notes := r73WireEffort(t, proto, req)
			if eff != "low" {
				t.Errorf("%s/%s disabled effort should become low, got %q", proto, model, eff)
			}
			if !strings.Contains(strings.Join(notes, "\n"), "replaced thinking effort") {
				t.Errorf("%s/%s expected loss note, got %v", proto, model, notes)
			}
			if !req.Thinking.Off() {
				t.Errorf("caller Thinking.Enabled mutated")
			}
		}
		// 支持关闭推理的非 pro gpt-5 保持 none。
		for _, model := range []string{"gpt-5", "gpt-5.1", "gpt-5.4"} {
			req := r67BaseReq(model)
			req.ResponseFormat = nil
			req.MaxTokens = 1024
			req.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOff()}
			eff, _, _ := r73WireEffort(t, proto, req)
			if eff != "none" {
				t.Errorf("%s/%s none should be preserved, got %q", proto, model, eff)
			}
		}
	}
}

func TestR73EffortLadderSnappingByModel(t *testing.T) {
	cases := []struct {
		model string
		in    string
		want  string
	}{
		{"gpt-5", "minimal", "minimal"},
		{"gpt-5-mini", "minimal", "minimal"},
		{"gpt-5.1", "minimal", "low"}, // 5.1 移除 minimal -> 向下折 low
		{"gpt-5.2", "minimal", "low"}, // 5.2 无 minimal
		{"gpt-5.1", "xhigh", "high"},  // 5.1 无 xhigh
		{"gpt-5.2", "xhigh", "xhigh"}, // 5.2 有 xhigh
		{"gpt-5.3", "xhigh", "high"},  // 仅 5.3-codex 有 xhigh，普通 5.3 无
		{"gpt-5.3-codex", "xhigh", "xhigh"},
		{"gpt-5.4", "max", "xhigh"}, // 5.4 无 max 有 xhigh
		{"gpt-5.6", "max", "max"},
		{"o3", "xhigh", "high"},
		{"gpt-4o", "xhigh", "xhigh"}, // 非 OpenAI 推理模型 fail-open（xhigh 原样或诊断报出，不被本整形改）
		{"gpt-oss-120b", "minimal", "minimal"},
	}
	for _, proto := range []string{codec.ProtocolChatCompletions, codec.ProtocolResponses} {
		for _, tc := range cases {
			req := r67BaseReq(tc.model)
			req.ResponseFormat = nil
			req.MaxTokens = 8192
			req.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Effort: tc.in}
			eff, _, _ := r73WireEffort(t, proto, req)
			if eff != tc.want {
				t.Errorf("%s/%s effort %q: want %q, got %q", proto, tc.model, tc.in, tc.want, eff)
			}
		}
	}
}
