package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r208EncodeGemini(t *testing.T, model string) (map[string]any, []string, map[string]any) {
	t.Helper()
	pp, fp := 0.3, 0.2
	n := 2
	req := &ir.Request{
		Model: model, MaxTokens: 512, PresencePenalty: &pp, FrequencyPenalty: &fp, Candidates: &n,
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
	}
	out, _ := codec.Outbound(codec.ProtocolGemini)
	body, notes, err := out.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	// 直调 EncodeRequest（不经 ShapeRequest 的编码器内部门控）也必须一致。
	direct, err := out.EncodeRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	var dm map[string]any
	if err := json.Unmarshal(direct, &dm); err != nil {
		t.Fatal(err)
	}
	return m, notes, dm
}

func TestR208Gemini36PenaltyGate(t *testing.T) {
	for _, model := range []string{"gemini-3.6-flash", "models/gemini-3.6-flash", "google/gemini-3.6-flash"} {
		t.Run(model, func(t *testing.T) {
			m, notes, dm := r208EncodeGemini(t, model)
			gc, _ := m["generationConfig"].(map[string]any)
			for _, k := range []string{"presencePenalty", "frequencyPenalty"} {
				if _, ok := gc[k]; ok {
					t.Errorf("%s: %s must be stripped on gemini-3.6-flash (upstream 400)", model, k)
				}
			}
			// candidateCount 在 3.6 无 400 确证，不得被顺带剥掉。
			if gc["candidateCount"] != float64(2) {
				t.Errorf("%s: candidateCount must stay at 2 on gemini-3.6-flash, got %v", model, gc["candidateCount"])
			}
			dgc, _ := dm["generationConfig"].(map[string]any)
			if _, ok := dgc["presencePenalty"]; ok {
				t.Errorf("%s: direct EncodeRequest must also omit presencePenalty on 3.6", model)
			}
			if _, ok := dgc["frequencyPenalty"]; ok {
				t.Errorf("%s: direct EncodeRequest must also omit frequencyPenalty on 3.6", model)
			}
			joined := strings.Join(notes, "\n")
			if !strings.Contains(joined, "dropped presence_penalty") || !strings.Contains(joined, "dropped frequency_penalty") {
				t.Errorf("%s: expected presence/frequency penalty drop notes, got %v", model, notes)
			}
			if strings.Contains(joined, "dropped candidate_count") {
				t.Errorf("%s: must not report candidate_count drop on 3.6, got %v", model, notes)
			}
		})
	}
}

func TestR208Gemini35PenaltyControlAnd37Candidate(t *testing.T) {
	m35, notes35, _ := r208EncodeGemini(t, "gemini-3.5-flash")
	gc35, _ := m35["generationConfig"].(map[string]any)
	if gc35["presencePenalty"] != 0.3 || gc35["frequencyPenalty"] != 0.2 || gc35["candidateCount"] != float64(2) {
		t.Errorf("gemini-3.5-flash must keep all penalty/candidate params: %v", gc35)
	}
	if strings.Contains(strings.Join(notes35, "\n"), "dropped presence_penalty") {
		t.Errorf("gemini-3.5-flash must not emit penalty drop note: %v", notes35)
	}

	m37, _, _ := r208EncodeGemini(t, "gemini-3.7-flash")
	gc37, _ := m37["generationConfig"].(map[string]any)
	if _, ok := gc37["candidateCount"]; ok {
		t.Errorf("gemini-3.7-flash must still strip candidateCount: %v", gc37)
	}
}
