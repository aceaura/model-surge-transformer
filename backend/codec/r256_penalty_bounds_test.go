package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r250vcEncodePenalties(t *testing.T, outProto, model string, pp, fp float64) (map[string]any, []string) {
	t.Helper()
	oc, _ := codec.Outbound(outProto)
	p1, p2 := pp, fp
	req := &ir.Request{
		Model: model, MaxTokens: 256,
		Messages:        []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
		PresencePenalty: &p1, FrequencyPenalty: &p2,
	}
	b, notes, err := oc.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("%s EncodeRequestLossy: %v", outProto, err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("unmarshal body: %v", err)
	}
	return m, notes
}

func r250vcWirePenalties(outProto string, m map[string]any) (float64, float64, bool, bool) {
	src := m
	if outProto == codec.ProtocolGemini {
		src, _ = m["generationConfig"].(map[string]any)
	}
	if src == nil {
		return 0, 0, false, false
	}
	pk, fk := "presence_penalty", "frequency_penalty"
	if outProto == codec.ProtocolGemini {
		pk, fk = "presencePenalty", "frequencyPenalty"
	}
	pv, pok := src[pk].(float64)
	fv, fok := src[fk].(float64)
	return pv, fv, pok, fok
}

func TestR250VCPenaltyAboveMaxClamped(t *testing.T) {
	cases := []struct{ proto, model string }{
		{codec.ProtocolChatCompletions, "gpt-4o"},
		{codec.ProtocolGemini, "gemini-2.5-flash"},
	}
	for _, c := range cases {
		m, notes := r250vcEncodePenalties(t, c.proto, c.model, 5.5, 3.25)
		pv, fv, pok, fok := r250vcWirePenalties(c.proto, m)
		if !pok || !fok || pv != 2.0 || fv != 2.0 {
			t.Errorf("%s: penalties (%v,%v) present=(%v,%v), want clamped to (2.0,2.0)", c.proto, pv, fv, pok, fok)
		}
		joined := strings.Join(notes, " | ")
		if !strings.Contains(joined, "rewrote presence_penalty") || !strings.Contains(joined, "rewrote frequency_penalty") {
			t.Errorf("%s: missing clamp rewrite notes: %v", c.proto, notes)
		}
	}
}

func TestR250VCPenaltyBelowMinClamped(t *testing.T) {
	cases := []struct{ proto, model string }{
		{codec.ProtocolChatCompletions, "gpt-4o"},
		{codec.ProtocolGemini, "gemini-2.5-flash"},
	}
	for _, c := range cases {
		m, notes := r250vcEncodePenalties(t, c.proto, c.model, -4.0, -10.25)
		pv, fv, pok, fok := r250vcWirePenalties(c.proto, m)
		if !pok || !fok || pv != -2.0 || fv != -2.0 {
			t.Errorf("%s: penalties (%v,%v) present=(%v,%v), want clamped to (-2.0,-2.0)", c.proto, pv, fv, pok, fok)
		}
		joined := strings.Join(notes, " | ")
		if !strings.Contains(joined, "rewrote presence_penalty") || !strings.Contains(joined, "rewrote frequency_penalty") {
			t.Errorf("%s: missing clamp rewrite notes: %v", c.proto, notes)
		}
		if !strings.Contains(joined, "minimum") {
			t.Errorf("%s: below-minimum note does not mention minimum: %v", c.proto, notes)
		}
	}
}

func TestR250VCPenaltyInRangeBoundaryPositive(t *testing.T) {
	for _, v := range []float64{-2.0, 2.0, -0.25, 0, 0.5} {
		for _, c := range []struct{ proto, model string }{
			{codec.ProtocolChatCompletions, "gpt-4o"},
			{codec.ProtocolGemini, "gemini-2.5-flash"},
		} {
			m, notes := r250vcEncodePenalties(t, c.proto, c.model, v, v)
			pv, fv, pok, fok := r250vcWirePenalties(c.proto, m)
			if !pok || !fok || pv != v || fv != v {
				t.Errorf("Positive %s v=%g: got (%v,%v) present=(%v,%v), want verbatim", c.proto, v, pv, fv, pok, fok)
			}
			joined := strings.Join(notes, " | ")
			if strings.Contains(joined, "rewrote presence_penalty") || strings.Contains(joined, "rewrote frequency_penalty") {
				t.Errorf("Positive %s v=%g: in-range value must not be clamp-noted: %v", c.proto, v, notes)
			}
		}
	}
}

func TestR250VCPenaltyUnsupportedAndGatedPositive(t *testing.T) {
	// Anthropic and Responses lack penalty slots: must stay dropped with loss notes, never clamped.
	for _, out := range []string{codec.ProtocolAnthropic, codec.ProtocolResponses} {
		m, notes := r250vcEncodePenalties(t, out, "claude-sonnet-4-5", 5.5, -9)
		_, _, pok, fok := r250vcWirePenalties(out, m)
		if pok || fok {
			t.Errorf("Positive %s: penalties must not appear on wire: %v", out, m)
		}
		joined := strings.Join(notes, " | ")
		if !strings.Contains(joined, "dropped presence_penalty") || strings.Contains(joined, "rewrote presence_penalty") {
			t.Errorf("Positive %s: expected dropped (not rewrote) penalty notes: %v", out, notes)
		}
	}
	// Gemini 3.6 rejects penalties with 400 and strips them in ShapeRequest before shapeParams:
	// out-of-range values must not produce spurious clamp notes on a parameter that is omitted.
	m, notes := r250vcEncodePenalties(t, codec.ProtocolGemini, "gemini-3.6-flash", 5.5, -9)
	_, _, pok, fok := r250vcWirePenalties(codec.ProtocolGemini, m)
	if pok || fok {
		t.Errorf("Positive gemini-3.6: penalties must stay stripped: %v", m)
	}
	joined := strings.Join(notes, " | ")
	if !strings.Contains(joined, "dropped presence_penalty") || strings.Contains(joined, "rewrote presence_penalty") {
		t.Errorf("Positive gemini-3.6: expected dropped notes without clamp notes: %v", notes)
	}
}
