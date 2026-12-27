package codec_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r78GeminiLogProbsEncode(t *testing.T, logProbs *bool, topLogProbs *int) (map[string]any, []string) {
	t.Helper()
	out, ok := codec.Outbound(codec.ProtocolGemini)
	if !ok {
		t.Fatal("no gemini outbound codec")
	}
	req := &ir.Request{
		Model: "gemini-2.5-flash", MaxTokens: 1024, LogProbs: logProbs, TopLogProbs: topLogProbs,
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
	}
	le := out.(codec.LossyEncoder)
	b, notes, err := le.EncodeRequestLossy(req)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := out.EncodeRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(plain, b) {
		t.Fatalf("EncodeRequest and EncodeRequestLossy bytes differ:\n%s\n%s", plain, b)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m, notes
}

func TestR78GeminiTopLogProbsClampedTo20(t *testing.T) {
	n := 50
	lpFalse := false
	m, notes := r78GeminiLogProbsEncode(t, &lpFalse, &n)
	gc := m["generationConfig"].(map[string]any)
	if gc["logprobs"] != float64(20) {
		t.Fatalf("logprobs = %v, want 20", gc["logprobs"])
	}
	if gc["responseLogprobs"] != true {
		t.Fatalf("responseLogprobs = %v, want true", gc["responseLogprobs"])
	}
	joined := strings.Join(notes, "\n")
	if !strings.Contains(joined, "replaced top_logprobs") {
		t.Errorf("expected clamp loss note, got %v", notes)
	}
	if !strings.Contains(joined, "rewrote logprobs") {
		t.Errorf("expected switch override note, got %v", notes)
	}
	if n != 50 || lpFalse {
		t.Fatal("caller values mutated")
	}
}

func TestR78GeminiTopLogProbsNormalAndSwitchBackfill(t *testing.T) {
	n := 5
	m, notes := r78GeminiLogProbsEncode(t, nil, &n)
	gc := m["generationConfig"].(map[string]any)
	if gc["logprobs"] != float64(5) || gc["responseLogprobs"] != true {
		t.Fatalf("unexpected logprobs pair: %v", gc)
	}
	if strings.Contains(strings.Join(notes, "\n"), "top_logprobs") || strings.Contains(strings.Join(notes, "\n"), "rewrote logprobs") {
		t.Errorf("unexpected logprobs rewrite notes: %v", notes)
	}
}

func TestR78GeminiTopLogProbsZeroAndNegative(t *testing.T) {
	for _, tc := range []struct {
		val      int
		wantDrop bool
	}{
		{0, false},
		{-3, true},
	} {
		n := tc.val
		lpTrue := true
		m, notes := r78GeminiLogProbsEncode(t, &lpTrue, &n)
		gc := m["generationConfig"].(map[string]any)
		if _, has := gc["logprobs"]; has {
			t.Errorf("top_logprobs=%d: logprobs key should be omitted, got %v", tc.val, gc["logprobs"])
		}
		if gc["responseLogprobs"] != true {
			t.Errorf("top_logprobs=%d: responseLogprobs should stay true, got %v", tc.val, gc["responseLogprobs"])
		}
		joined := strings.Join(notes, "\n")
		if tc.wantDrop && !strings.Contains(joined, "dropped top_logprobs") {
			t.Errorf("top_logprobs=%d: expected drop note, got %v", tc.val, notes)
		}
		if !tc.wantDrop && strings.Contains(joined, "dropped top_logprobs") {
			t.Errorf("top_logprobs=0 should not emit loss note, got %v", notes)
		}
	}
}

func TestR78GeminiLogProbsNilTopUnchanged(t *testing.T) {
	lpTrue, lpFalse := true, false
	for _, lp := range []*bool{nil, &lpTrue, &lpFalse} {
		m, _ := r78GeminiLogProbsEncode(t, lp, nil)
		gc := m["generationConfig"].(map[string]any)
		if _, has := gc["logprobs"]; has {
			t.Errorf("unexpected logprobs key: %v", gc)
		}
		if lp == nil {
			if _, has := gc["responseLogprobs"]; has {
				t.Errorf("expected responseLogprobs omitted, got %v", gc)
			}
		} else if gc["responseLogprobs"] != *lp {
			t.Errorf("responseLogprobs = %v, want %v", gc["responseLogprobs"], *lp)
		}
	}
}
