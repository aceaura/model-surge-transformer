package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r167Encode(t *testing.T, proto, model string, req *ir.Request) (map[string]any, []string) {
	t.Helper()
	oc, ok := codec.Outbound(proto)
	if !ok {
		t.Fatalf("Outbound(%s) not found", proto)
	}
	cp := *req
	cp.Model = model
	le, ok := oc.(codec.LossyEncoder)
	if !ok {
		t.Fatalf("Outbound(%s) is not LossyEncoder", proto)
	}
	body, notes, err := le.EncodeRequestLossy(&cp)
	if err != nil {
		t.Fatalf("EncodeRequestLossy(%s, %s): %v", proto, model, err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("unmarshal body: %v (%s)", err, body)
	}
	return m, notes
}

func TestNonReasoningOpenAIDropsDisabledReasoningEffort(t *testing.T) {
	for _, proto := range []string{codec.ProtocolChatCompletions, codec.ProtocolResponses} {
		for _, model := range []string{"gpt-4o", "gpt-4o-mini", "gpt-4.1-mini"} {
			req := r67BaseReq(model)
			req.ResponseFormat = nil
			req.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOff()}
			m, notes := r167Encode(t, proto, model, req)
			key := "reasoning_effort"
			if proto == codec.ProtocolResponses {
				key = "reasoning"
			}
			if v, ok := m[key]; ok {
				t.Errorf("%s/%s: %s must be omitted on non-reasoning model, got %v", proto, model, key, v)
			}
			joined := strings.Join(notes, "\n")
			if !strings.Contains(joined, "dropped thinking") {
				t.Errorf("%s/%s: expected dropped thinking note, got %v", proto, model, notes)
			}
		}
	}
}

func TestNonReasoningOpenAIStripsEncryptedReasoningInclude(t *testing.T) {
	for _, off := range []bool{false, true} {
		req := r67BaseReq("gpt-4o-mini")
		req.ResponseFormat = nil
		if off {
			req.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOff()}
		}
		req.Include = []string{"reasoning.encrypted_content", "message.output_text.logprobs"}
		m, notes := r167Encode(t, codec.ProtocolResponses, "gpt-4o-mini", req)
		inc, _ := m["include"].([]any)
		if len(inc) != 1 || inc[0] != "message.output_text.logprobs" {
			t.Errorf("off=%v: include must keep only message.output_text.logprobs, got %v", off, m["include"])
		}
		joined := strings.Join(notes, "\n")
		if !strings.Contains(joined, "dropped include") {
			t.Errorf("off=%v: expected dropped include note, got %v", off, notes)
		}
		if !off && strings.Contains(joined, "dropped thinking") {
			t.Errorf("Thinking nil should not emit dropped thinking note: %v", notes)
		}
	}
}

func TestNonReasoningGateLeavesReasoningAndUnknownModelsUntouched(t *testing.T) {
	for _, proto := range []string{codec.ProtocolChatCompletions, codec.ProtocolResponses} {
		// R73 红线：gpt-4o + Thinking.On() 保留 xhigh。
		reqOn := r67BaseReq("gpt-4o")
		reqOn.ResponseFormat = nil
		reqOn.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Effort: "xhigh"}
		mOn, _ := r167Encode(t, proto, "gpt-4o", reqOn)
		effOn := ""
		if proto == codec.ProtocolChatCompletions {
			effOn, _ = mOn["reasoning_effort"].(string)
		} else if r, _ := mOn["reasoning"].(map[string]any); r != nil {
			effOn, _ = r["effort"].(string)
		}
		if effOn != "xhigh" {
			t.Errorf("%s: R73 lock broken, gpt-4o On() xhigh became %q", proto, effOn)
		}

		// 推理模型 Off() 仍走 R73 改写为 low。
		for _, model := range []string{"o3", "gpt-5.2-pro"} {
			reqOff := r67BaseReq(model)
			reqOff.ResponseFormat = nil
			reqOff.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOff()}
			mOff, _ := r167Encode(t, proto, model, reqOff)
			effOff := ""
			if proto == codec.ProtocolChatCompletions {
				effOff, _ = mOff["reasoning_effort"].(string)
			} else if r, _ := mOff["reasoning"].(map[string]any); r != nil {
				effOff, _ = r["effort"].(string)
			}
			if effOff != "low" {
				t.Errorf("%s/%s: R73 rewrite-to-low broken, got %q", proto, model, effOff)
			}
		}

		// 未识别路由 fail-open。
		for _, model := range []string{"m", "my-gateway-route"} {
			reqU := r67BaseReq(model)
			reqU.ResponseFormat = nil
			reqU.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOff()}
			mU, _ := r167Encode(t, proto, model, reqU)
			hasKey := false
			if proto == codec.ProtocolChatCompletions {
				_, hasKey = mU["reasoning_effort"]
			} else {
				_, hasKey = mU["reasoning"]
			}
			if !hasKey {
				t.Errorf("%s/%s: unknown model must keep fail-open reasoning off field", proto, model)
			}
		}
	}
}
