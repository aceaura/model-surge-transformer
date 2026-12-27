package codec_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r82EncodeSummary(t *testing.T, proto string, th *ir.ThinkingConfig) (map[string]any, []string, *ir.Request) {
	t.Helper()
	out, ok := codec.Outbound(proto)
	if !ok {
		t.Fatal("no outbound codec")
	}
	req := &ir.Request{
		Model: "gpt-5", MaxTokens: 1024, Thinking: th,
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
	}
	b, notes, err := out.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := out.EncodeRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(plain, b) {
		t.Fatalf("%s: EncodeRequest and EncodeRequestLossy differ:\n%s\n%s", proto, plain, b)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m, notes, req
}

func TestR82OpenAIReasoningSummaryNone(t *testing.T) {
	// 开启思考 + summary:"none" → 省略 none、回落 auto、思考仍开启。
	th := &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Effort: "medium", Summary: "none"}
	m, notes, req := r82EncodeSummary(t, codec.ProtocolResponses, th)
	rw, ok := m["reasoning"].(map[string]any)
	if !ok {
		t.Fatalf("reasoning object missing: %v", m)
	}
	if rw["summary"] == "none" || rw["summary"] != "auto" {
		t.Errorf("expected summary auto (none rejected by OpenAI), got %v", rw["summary"])
	}
	if !strings.Contains(strings.Join(notes, "\n"), "dropped reasoning.summary") {
		t.Errorf("expected dropped reasoning.summary note, got %v", notes)
	}
	if th.Summary != "none" || req.Thinking.Summary != "none" {
		t.Errorf("caller Thinking.Summary mutated")
	}
	// 开关未表态、只有 summary:"none" → 整个 reasoning 不写（其余无子参数）。
	m2, _, _ := r82EncodeSummary(t, codec.ProtocolResponses, &ir.ThinkingConfig{Summary: "none"})
	if rw2, has := m2["reasoning"]; has {
		if _, hasS := rw2.(map[string]any)["summary"]; hasS {
			t.Errorf("summary none should not be emitted without thinking: %v", rw2)
		}
	}
	// 合法档位原样保留且不报损。
	for _, s := range []string{"auto", "concise", "detailed"} {
		ms, ns, _ := r82EncodeSummary(t, codec.ProtocolResponses, &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Summary: s})
		if ms["reasoning"].(map[string]any)["summary"] != s {
			t.Errorf("summary %s changed: %v", s, ms["reasoning"])
		}
		if strings.Contains(strings.Join(ns, "\n"), "dropped reasoning.summary") {
			t.Errorf("unexpected note for %s: %v", s, ns)
		}
	}
}
