package codec_test

import (
	"strings"
	"testing"

	"encoding/json"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r71Req(model string) *ir.Request {
	t := 0.7
	p := 0.9
	lp := true
	topLP := 3
	return &ir.Request{
		Model: model, MaxTokens: 2048,
		Temperature: &t, TopP: &p, LogProbs: &lp, TopLogProbs: &topLP,
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
	}
}

func r71EncodeTo(t *testing.T, target string, req *ir.Request) (map[string]any, []string, error) {
	t.Helper()
	out, ok := codec.Outbound(target)
	if !ok {
		t.Fatalf("no outbound %s", target)
	}
	orig := req.Clone()
	body, notes, err := out.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		return nil, notes, err
	}
	if (req.Temperature == nil) != (orig.Temperature == nil) || (req.TopP == nil) != (orig.TopP == nil) ||
		(req.LogProbs == nil) != (orig.LogProbs == nil) || (req.TopLogProbs == nil) != (orig.TopLogProbs == nil) {
		t.Fatalf("caller IR sampling fields mutated")
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	return m, notes, nil
}

func r71AllAbsent(m map[string]any, keys ...string) bool {
	for _, k := range keys {
		if _, ok := m[k]; ok {
			return false
		}
	}
	return true
}

func TestR71OpenAIReasoningModelsStripSamplingAtDefaultOrExplicitEffort(t *testing.T) {
	keysChat := []string{"temperature", "top_p", "logprobs", "top_logprobs"}
	for _, proto := range []string{codec.ProtocolChatCompletions, codec.ProtocolResponses} {
		keys := keysChat
		if proto == codec.ProtocolResponses {
			keys = []string{"temperature", "top_p", "top_logprobs"}
		}
		// 显式推理开启（带 effort 或带预算）时剥离。
		for _, model := range []string{"o3", "o4-mini", "gpt-5", "gpt-5.2", "gpt-5-pro", "openai/gpt-5.4-pro"} {
			req := r71Req(model)
			req.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Effort: "medium"}
			m, notes, err := r71EncodeTo(t, proto, req)
			if err != nil {
				t.Fatal(err)
			}
			if !r71AllAbsent(m, keys...) {
				t.Errorf("%s/%s: sampling should be stripped: %v", proto, model, m)
			}
			if !strings.Contains(strings.Join(notes, "\n"), "dropped temperature") {
				t.Errorf("%s/%s: expected temperature drop note, got %v", proto, model, notes)
			}
		}
		// 未表态思考时，默认仍推理的模型也剥离（gpt-5.0、gpt-5.5、o3、-pro）。
		for _, model := range []string{"gpt-5", "gpt-5.5", "gpt-5.2-pro", "o3", "gpt-6"} {
			m, _, err := r71EncodeTo(t, proto, r71Req(model))
			if err != nil {
				t.Fatal(err)
			}
			if !r71AllAbsent(m, keys...) {
				t.Errorf("%s/%s omitted thinking should strip sampling: %v", proto, model, m)
			}
		}
	}
}

func TestR71OpenAIGPT5xEffortNoneKeepsSampling(t *testing.T) {
	for _, proto := range []string{codec.ProtocolChatCompletions, codec.ProtocolResponses} {
		// 显式关闭思考 → reasoning effort "none"。
		for _, model := range []string{"gpt-5.1", "gpt-5.2", "gpt-5.3", "gpt-5.4"} {
			req := r71Req(model)
			req.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOff()}
			m, _, err := r71EncodeTo(t, proto, req)
			if err != nil {
				t.Fatal(err)
			}
			if m["temperature"] != 0.7 || m["top_p"] != 0.9 {
				t.Errorf("%s/%s effort=none should keep sampling: %v", proto, model, m)
			}
			if proto == codec.ProtocolChatCompletions && m["logprobs"] != true {
				t.Errorf("chat effort=none should keep logprobs: %v", m)
			}
		}
		// gpt-5.1~5.4 省略 effort 时上游默认 none，也保留采样。
		for _, model := range []string{"gpt-5.1", "gpt-5.4-20261201"} {
			m, _, err := r71EncodeTo(t, proto, r71Req(model))
			if err != nil {
				t.Fatal(err)
			}
			if m["temperature"] != 0.7 || m["top_p"] != 0.9 {
				t.Errorf("%s/%s default-none model should keep sampling: %v", proto, model, m)
			}
		}
	}
}

func TestR71NonReasoningAndFailOpenModelsKeepSampling(t *testing.T) {
	for _, model := range []string{"gpt-4o", "gpt-4.1", "gpt-oss-120b", "my-gateway-route"} {
		req := r71Req(model)
		req.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Effort: "medium"}
		for _, proto := range []string{codec.ProtocolChatCompletions, codec.ProtocolResponses} {
			m, _, err := r71EncodeTo(t, proto, req)
			if err != nil {
				t.Fatal(err)
			}
			if m["temperature"] != 0.7 || m["top_p"] != 0.9 {
				t.Errorf("%s/%s should keep sampling: %v", proto, model, m)
			}
		}
	}
}
