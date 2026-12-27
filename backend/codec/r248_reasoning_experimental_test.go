// Candidate C: OpenAI Responses reasoning.experimental passthrough and cross-family drop notes.
// Package: codec_test
// Placement path (new file, relative to backend/): codec/r242s_candidateC_test.go
// Run from backend/: go test ./codec -run '^TestR242SC' -count=1 -v
package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r242scLossyReq(t *testing.T, outProto, body string) (*ir.Request, map[string]any, []string) {
	t.Helper()
	ic, ok := codec.Inbound(codec.ProtocolResponses)
	if !ok {
		t.Fatal("responses inbound not registered")
	}
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("responses decode: %v", err)
	}
	oc, ok := codec.Outbound(outProto)
	if !ok {
		t.Fatalf("outbound %s not registered", outProto)
	}
	le, ok := oc.(codec.LossyEncoder)
	if !ok {
		t.Fatalf("%s missing LossyEncoder", outProto)
	}
	raw, notes, err := le.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("%s EncodeRequestLossy: %v", outProto, err)
	}
	plain, err := oc.EncodeRequest(req)
	if err != nil || string(plain) != string(raw) {
		t.Fatalf("%s EncodeRequest mismatch or err: %v", outProto, err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal encoded body: %v", err)
	}
	return req, m, notes
}

func r242scExperimentalDeadline(m map[string]any) string {
	r, _ := m["reasoning"].(map[string]any)
	ex, _ := r["experimental"].(map[string]any)
	p, _ := ex["persistent"].(map[string]any)
	s, _ := p["deadline"].(string)
	return s
}

func TestR242SCReasoningExperimentalRoundTrip(t *testing.T) {
	_, m, notes := r242scLossyReq(t, codec.ProtocolResponses,
		`{"model":"gpt-5.5","input":"hi","reasoning":{"effort":"high","summary":"detailed","experimental":{"persistent":{"deadline":"24h"}}}}`)
	if got := r242scExperimentalDeadline(m); got != "24h" {
		t.Fatalf("reasoning.experimental.persistent.deadline = %q, want 24h; body=%v", got, m["reasoning"])
	}
	r := m["reasoning"].(map[string]any)
	if r["effort"] != "high" || r["summary"] != "detailed" {
		t.Fatalf("existing reasoning fields altered: %v", r)
	}
	if strings.Contains(strings.Join(notes, "\n"), "reasoning experimental") {
		t.Fatalf("same-family passthrough must not report reasoning experimental drop: %v", notes)
	}
}

func TestR242SCReasoningExperimentalOnlyNoEffort(t *testing.T) {
	req, m, _ := r242scLossyReq(t, codec.ProtocolResponses,
		`{"model":"gpt-5.5","input":"hi","reasoning":{"experimental":{"persistent":{"deadline":"24h"}}}}`)
	if req.Thinking == nil || req.Thinking.Enabled != nil {
		t.Fatalf("experimental-only reasoning must leave Enabled tri-state nil")
	}
	if got := r242scExperimentalDeadline(m); got != "24h" {
		t.Fatalf("experimental-only reasoning lost on wire: %v", m["reasoning"])
	}
	if _, hasEffort := m["reasoning"].(map[string]any)["effort"]; hasEffort {
		t.Fatalf("must not invent effort when client gave none: %v", m["reasoning"])
	}
}

func TestR242SCReasoningExperimentalCrossFamilyDropNote(t *testing.T) {
	body := `{"model":"gpt-5.5","input":"hi","reasoning":{"effort":"high","experimental":{"persistent":{"deadline":"24h"}}}}`
	for _, out := range []string{codec.ProtocolAnthropic, codec.ProtocolChatCompletions, codec.ProtocolGemini} {
		_, m, notes := r242scLossyReq(t, out, body)
		if !strings.Contains(strings.Join(notes, "\n"), "reasoning experimental") {
			t.Fatalf("%s cross-family lossy notes missing reasoning experimental drop: %v", out, notes)
		}
		if _, ok := m["experimental"]; ok {
			t.Fatalf("%s leaked top-level experimental: %v", out, m)
		}
	}
}

func TestR242SCPositiveSubParamsAndNullExperimentalIntact(t *testing.T) {
	_, m, _ := r242scLossyReq(t, codec.ProtocolResponses,
		`{"model":"gpt-5.5","input":"hi","reasoning":{"effort":"high","context":"all_turns","mode":"pro","summary":"concise","experimental":null}}`)
	r, ok := m["reasoning"].(map[string]any)
	if !ok || r["context"] != "all_turns" || r["mode"] != "pro" || r["summary"] != "concise" || r["effort"] != "high" {
		t.Fatalf("context/mode/summary round-trip broken: %v", m["reasoning"])
	}
	if _, ok := r["experimental"]; ok {
		t.Fatalf("explicit null experimental must stay absent: %v", r)
	}
	_, _, crossNotes := r242scLossyReq(t, codec.ProtocolChatCompletions,
		`{"model":"gpt-5.5","input":"hi","reasoning":{"effort":"high","context":"all_turns","mode":"pro"}}`)
	joined := strings.Join(crossNotes, "\n")
	if !strings.Contains(joined, "reasoning context scope") || !strings.Contains(joined, "reasoning mode") {
		t.Fatalf("existing context/mode cross-family notes broken: %v", crossNotes)
	}
}

func TestR242SCPositiveBasicEffortParity(t *testing.T) {
	ic, _ := codec.Inbound(codec.ProtocolChatCompletions)
	cReq, err := ic.DecodeRequest([]byte(`{"model":"gpt-5.5","messages":[{"role":"user","content":"hi"}],"reasoning_effort":"high"}`))
	if err != nil || cReq.Thinking == nil || !cReq.Thinking.On() || cReq.Thinking.Effort != "high" {
		t.Fatalf("chat effort high decode broken: err=%v", err)
	}
	oc, _ := codec.Outbound(codec.ProtocolChatCompletions)
	b, err := oc.EncodeRequest(cReq)
	if err != nil || !strings.Contains(string(b), `"reasoning_effort":"high"`) {
		t.Fatalf("chat effort high encode broken: %s err=%v", b, err)
	}
}
