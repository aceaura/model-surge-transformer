package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

const r67Schema = `{"type":"object","properties":{"answer":{"type":"string"}},"required":["answer"],"additionalProperties":false}`

func r67Encode(t *testing.T, req *ir.Request) (map[string]any, []string) {
	t.Helper()
	out, _ := codec.Outbound(codec.ProtocolAnthropic)
	body, notes, err := out.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy: %v", err)
	}
	body2, err := out.EncodeRequest(req)
	if err != nil || string(body2) != string(body) {
		t.Fatalf("EncodeRequest mismatch err=%v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	return m, notes
}

func r67HasFormat(m map[string]any) bool {
	oc, _ := m["output_config"].(map[string]any)
	if oc == nil {
		return false
	}
	_, ok := oc["format"]
	return ok
}

func r67BaseReq(model string) *ir.Request {
	return &ir.Request{
		Model:          model,
		MaxTokens:      1024,
		ResponseFormat: &ir.ResponseFormat{Kind: ir.ResponseFormatSchema, Schema: r67Schema},
		Messages:       []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "q"}}}},
	}
}

func TestR67Pre45ModelsOmitOutputFormat(t *testing.T) {
	for _, model := range []string{
		"claude-3-5-sonnet-20241022", "claude-3-5-haiku-latest",
		"claude-3-7-sonnet-latest", "claude-sonnet-4-20250514",
		"claude-opus-4-20250514", "claude-opus-4-1-20250805",
	} {
		req := r67BaseReq(model)
		m, notes := r67Encode(t, req)
		if r67HasFormat(m) {
			t.Errorf("%s: format should be omitted on pre-4.5 model: %v", model, m["output_config"])
		}
		if req.ResponseFormat == nil {
			t.Errorf("%s: caller req.ResponseFormat mutated to nil", model)
		}
		if !strings.Contains(strings.Join(notes, "\n"), "replaced response_format schema") {
			t.Errorf("%s: expected loss note, got %v", model, notes)
		}
	}

	for _, model := range []string{
		"claude-sonnet-4-5", "claude-haiku-4-5", "claude-opus-4-5",
		"claude-sonnet-4-6", "claude-opus-4-7", "claude-opus-5", "m",
	} {
		m, _ := r67Encode(t, r67BaseReq(model))
		if !r67HasFormat(m) {
			t.Errorf("%s: format should be kept, got output_config=%v", model, m["output_config"])
		}
	}
}

func TestR67AssistantPrefillOmitsFormatKeepsEffort(t *testing.T) {
	req := r67BaseReq("claude-sonnet-4-6")
	req.MaxTokens = 4096 // 给 1024 最小思考预算留足空间，避免 shapeParams 因额度不足关掉 thinking。
	req.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Adaptive: true, Effort: "high"}
	req.Messages = append(req.Messages, ir.Message{Role: ir.RoleAssistant, Content: []ir.Block{{Type: ir.BlockText, Text: "{"}}})
	m, notes := r67Encode(t, req)
	if r67HasFormat(m) {
		t.Fatalf("format must be omitted with assistant prefill: %v", m["output_config"])
	}
	oc, _ := m["output_config"].(map[string]any)
	if oc["effort"] != "high" {
		t.Fatalf("effort must survive format omission: %v", m["output_config"])
	}
	if !strings.Contains(strings.Join(notes, "\n"), "assistant prefill") {
		t.Fatalf("expected prefill reason in notes, got %v", notes)
	}
}

func TestR67EnabledCitationsOmitFormatOnlyWhenOnWire(t *testing.T) {
	yes := true
	no := false

	// 开启引用的 PDF：output_config.format 省略。
	req := r67BaseReq("claude-sonnet-4-6")
	req.Messages[0].Content = append(req.Messages[0].Content, ir.Block{
		Type: ir.BlockDocument,
		Media: &ir.Media{MediaType: "application/pdf", Data: "JVBERi0=",
			CitationsEnabled: &yes},
	})
	m, notes := r67Encode(t, req)
	if r67HasFormat(m) || !strings.Contains(strings.Join(notes, "\n"), "citations") {
		t.Fatalf("expected format omitted with citations enabled, got oc=%v notes=%v", m["output_config"], notes)
	}

	// 显式关闭引用（enabled:false）：不冲突，format 保留。
	req2 := r67BaseReq("claude-sonnet-4-6")
	req2.Messages[0].Content = append(req2.Messages[0].Content, ir.Block{
		Type: ir.BlockDocument,
		Media: &ir.Media{MediaType: "application/pdf", Data: "JVBERi0=",
			CitationsEnabled: &no},
	})
	m2, _ := r67Encode(t, req2)
	if !r67HasFormat(m2) {
		t.Fatalf("citations.enabled=false should not block format")
	}

	// 无载荷文档（编码器跳过、不会写出 citations）：format 保留。
	req3 := r67BaseReq("claude-sonnet-4-6")
	req3.Messages[0].Content = append(req3.Messages[0].Content, ir.Block{
		Type:  ir.BlockDocument,
		Media: &ir.Media{MediaType: "application/pdf", CitationsEnabled: &yes},
	})
	m3, _ := r67Encode(t, req3)
	if !r67HasFormat(m3) {
		t.Fatalf("payload-less skipped document should not block format")
	}
}
