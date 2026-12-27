package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r206EncodeResponses(t *testing.T, req *ir.Request) (map[string]any, []string) {
	t.Helper()
	out, ok := codec.Outbound(codec.ProtocolResponses)
	if !ok {
		t.Fatal("responses outbound codec missing")
	}
	body, notes, err := out.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	return m, notes
}

func r206HasInclude(m map[string]any, want string) bool {
	arr, _ := m["include"].([]any)
	for _, v := range arr {
		if s, ok := v.(string); ok && s == want {
			return true
		}
	}
	return false
}

func TestR206ResponsesReasoningStripsIncludeLogprobs(t *testing.T) {
	cases := []struct {
		name  string
		model string
		th    *ir.ThinkingConfig
	}{
		{"gpt5-default", "gpt-5", nil},
		{"o3-default", "o3", nil},
		{"gpt5.2-explicit-effort", "gpt-5.2", &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Effort: "medium"}},
		{"gpt5-pro-none-not-exempt", "gpt-5-pro", &ir.ThinkingConfig{Enabled: ir.ThinkingOff()}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			orig := []string{"message.output_text.logprobs", "file_search_call.results", "message.output_text.logprobs"}
			req := &ir.Request{
				Model: tc.model, MaxTokens: 1024, Include: orig, Thinking: tc.th,
				Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
			}
			m, notes := r206EncodeResponses(t, req)
			if r206HasInclude(m, "message.output_text.logprobs") {
				t.Errorf("%s: include must not retain message.output_text.logprobs on reasoning model: %v", tc.model, m["include"])
			}
			if !r206HasInclude(m, "file_search_call.results") {
				t.Errorf("%s: other include entries must be preserved: %v", tc.model, m["include"])
			}
			joined := strings.Join(notes, "\n")
			if !strings.Contains(joined, "dropped include") || !strings.Contains(joined, "logprobs") {
				t.Errorf("%s: expected dropped include logprobs note, got %v", tc.model, notes)
			}
			// 调用方底层数组不得被原地删改。
			if len(orig) != 3 || orig[0] != "message.output_text.logprobs" || orig[1] != "file_search_call.results" || orig[2] != "message.output_text.logprobs" {
				t.Errorf("%s: caller Include backing array mutated: %v", tc.model, orig)
			}
		})
	}

	// 只有 logprobs 一项时也应干净移除。
	req := &ir.Request{
		Model: "gpt-5", MaxTokens: 1024,
		Include:  []string{"message.output_text.logprobs"},
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
	}
	m, _ := r206EncodeResponses(t, req)
	if r206HasInclude(m, "message.output_text.logprobs") {
		t.Errorf("sole logprobs include entry must be removed: %v", m["include"])
	}
}

func TestR206ResponsesIncludeLogprobsExemptions(t *testing.T) {
	cases := []struct {
		name  string
		model string
		th    *ir.ThinkingConfig
	}{
		{"gpt5.1-explicit-none", "gpt-5.1", &ir.ThinkingConfig{Enabled: ir.ThinkingOff()}},
		{"gpt5.4-default-none", "gpt-5.4", nil},
		{"non-reasoning-gpt4o", "gpt-4o", nil},
		{"fail-open-native", "native", &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Effort: "medium"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := &ir.Request{
				Model: tc.model, MaxTokens: 1024, Thinking: tc.th,
				Include:  []string{"message.output_text.logprobs"},
				Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
			}
			m, notes := r206EncodeResponses(t, req)
			if !r206HasInclude(m, "message.output_text.logprobs") {
				t.Errorf("%s: include logprobs must be kept: %v", tc.model, m["include"])
			}
			for _, n := range notes {
				if strings.Contains(n, "dropped include") {
					t.Errorf("%s: must not emit dropped include note, got %v", tc.model, notes)
				}
			}
		})
	}
}
