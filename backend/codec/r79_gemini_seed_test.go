package codec_test

import (
	"bytes"
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r79GeminiSeedEncode(t *testing.T, model string, seed *int) (map[string]any, []string) {
	t.Helper()
	out, ok := codec.Outbound(codec.ProtocolGemini)
	if !ok {
		t.Fatal("no gemini outbound codec")
	}
	req := &ir.Request{
		Model: model, MaxTokens: 1024, Seed: seed,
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

func TestR79GeminiSeedClampsInt32Overflow(t *testing.T) {
	for _, tc := range []struct {
		in   int
		want float64
	}{
		{3000000000, math.MaxInt32},
		{math.MaxInt32 + 1, math.MaxInt32},
		{-3000000000, math.MinInt32},
		{math.MinInt32 - 1, math.MinInt32},
	} {
		s := tc.in
		m, notes := r79GeminiSeedEncode(t, "gemini-2.5-flash", &s)
		gc := m["generationConfig"].(map[string]any)
		if gc["seed"] != tc.want {
			t.Errorf("seed %d: got %v, want %v", tc.in, gc["seed"], tc.want)
		}
		if !strings.Contains(strings.Join(notes, "\n"), "replaced seed") {
			t.Errorf("seed %d: expected loss note, got %v", tc.in, notes)
		}
		if s != tc.in {
			t.Errorf("caller seed mutated")
		}
	}
}

func TestR79GeminiSeedInRangeAndNilUnchanged(t *testing.T) {
	for _, v := range []int{0, -1, 4242, math.MaxInt32, math.MinInt32} {
		s := v
		m, notes := r79GeminiSeedEncode(t, "gemini-3-pro", &s)
		gc := m["generationConfig"].(map[string]any)
		if gc["seed"] != float64(v) {
			t.Errorf("seed %d changed to %v", v, gc["seed"])
		}
		if strings.Contains(strings.Join(notes, "\n"), "replaced seed") {
			t.Errorf("unexpected seed note for %d: %v", v, notes)
		}
	}
	m, _ := r79GeminiSeedEncode(t, "m", nil)
	if _, has := m["generationConfig"].(map[string]any)["seed"]; has {
		t.Error("nil seed should not write seed key")
	}
}
