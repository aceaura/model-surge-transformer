package chatcompletions_test

import (
	"bytes"
	"encoding/json"
	"testing"

	transformer "github.com/aceaura/model-surge-transformer/backend"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r228ChatOut(t *testing.T) codec.OutboundCodec {
	t.Helper()
	oc, ok := codec.Outbound("chat_completions")
	if !ok {
		t.Fatalf("chat_completions outbound not registered")
	}
	return oc
}

func waveVEncodeChat(t *testing.T, req *ir.Request) (map[string]any, []byte) {
	t.Helper()
	oc := r228ChatOut(t)
	plain, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("EncodeRequest failed: %v", err)
	}
	le, ok := oc.(codec.LossyEncoder)
	if !ok {
		t.Fatalf("chat outbound does not implement codec.LossyEncoder")
	}
	lossy, notes, err := le.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy failed: %v", err)
	}
	if !bytes.Equal(plain, lossy) {
		t.Errorf("EncodeRequest and EncodeRequestLossy bytes differ:\n%s\n%s", plain, lossy)
	}
	var m map[string]any
	if err := json.Unmarshal(lossy, &m); err != nil {
		t.Fatalf("chat body is not JSON object: %v", err)
	}
	return m, notesBytes(notes)
}

func notesBytes(notes []string) []byte {
	b, _ := json.Marshal(notes)
	return b
}

// Positive control 1: explicit logprobs:true together with top_logprobs:5 keeps both.
func TestR228ChatLogProbsControlBothSet(t *testing.T) {
	on := true
	n := 5
	req := &ir.Request{
		Model:       "gpt-4o",
		LogProbs:    &on,
		TopLogProbs: &n,
		Messages:    []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
	}
	m, _ := waveVEncodeChat(t, req)
	if m["logprobs"] != true {
		t.Errorf("control: logprobs = %v, want true", m["logprobs"])
	}
	if m["top_logprobs"] != float64(5) {
		t.Errorf("control: top_logprobs = %v, want 5", m["top_logprobs"])
	}
}

// Positive control 2: explicit logprobs:false without top_logprobs stays logprobs:false.
func TestR228ChatLogProbsControlSwitchOffOnly(t *testing.T) {
	off := false
	req := &ir.Request{
		Model:    "gpt-4o",
		LogProbs: &off,
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
	}
	m, _ := waveVEncodeChat(t, req)
	if m["logprobs"] != false {
		t.Errorf("control: logprobs = %v, want false", m["logprobs"])
	}
	if _, ok := m["top_logprobs"]; ok {
		t.Errorf("control: top_logprobs should be absent, body=%v", m)
	}
}

// Positive control 3: Responses same-protocol roundtrip keeps top_logprobs-only shape
// (Responses API has top_logprobs knob and no logprobs boolean).
func TestR228ResponsesTopLogProbsControlSameProtocol(t *testing.T) {
	in, ok := codec.Inbound("responses")
	if !ok {
		t.Fatalf("responses inbound not registered")
	}
	req, err := in.DecodeRequest([]byte(`{"model":"gpt-4o","input":"hi","top_logprobs":3}`))
	if err != nil {
		t.Fatalf("decode responses request: %v", err)
	}
	oc, ok := codec.Outbound("responses")
	if !ok {
		t.Fatalf("responses outbound not registered")
	}
	body, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("encode responses request: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	if m["top_logprobs"] != float64(3) {
		t.Errorf("responses control: top_logprobs = %v, want 3 (body %s)", m["top_logprobs"], body)
	}
	if _, ok := m["logprobs"]; ok {
		t.Errorf("responses control: unexpected logprobs boolean in responses body %s", body)
	}
}

// Target 1: Responses client sends only top_logprobs (Responses API has no logprobs bool).
// When routed to Chat upstream, OpenAI Chat requires logprobs:true whenever top_logprobs is present.
func TestR228ChatBackfillsLogProbsSwitchForResponsesClient(t *testing.T) {
	tf, err := transformer.New()
	if err != nil {
		t.Fatalf("transformer.New: %v", err)
	}
	dr, err := tf.DecodeRequest("responses", []byte(`{"model":"gpt-4o","input":"hi","top_logprobs":5}`))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	er, err := tf.EncodeRequestFrom("responses", dr.Request, transformer.Target{Protocol: "chat_completions", NativeModel: "gpt-4o"})
	if err != nil {
		t.Fatalf("EncodeRequestFrom: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(er.Body, &m); err != nil {
		t.Fatalf("upstream chat body unmarshal: %v", err)
	}
	if m["logprobs"] != true {
		t.Errorf("Responses top_logprobs=5 converted to Chat without logprobs:true: logprobs=%v body=%s", m["logprobs"], er.Body)
	}
	if m["top_logprobs"] != float64(5) {
		t.Errorf("top_logprobs = %v, want 5", m["top_logprobs"])
	}
}

// Target 2: IR TopLogProbs without LogProbs (or with explicit LogProbs=false, or 0) must
// emit a self-consistent Chat pair and must not mutate caller IR.
func TestR228ChatBackfillsSwitchFromIRAndDoesNotMutate(t *testing.T) {
	n5, n0 := 5, 0
	off := false
	cases := []struct {
		name string
		lp   *bool
		top  *int
		want float64
	}{
		{"only top_logprobs 5", nil, &n5, 5},
		{"top_logprobs 0 requires logprobs switch", nil, &n0, 0},
		{"explicit logprobs false overridden by count", &off, &n5, 5},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := &ir.Request{
				Model:       "gpt-4o",
				LogProbs:    tc.lp,
				TopLogProbs: tc.top,
				Messages:    []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
			}
			m, _ := waveVEncodeChat(t, req)
			if m["logprobs"] != true {
				t.Errorf("logprobs = %v, want true (%s)", m["logprobs"], m["logprobs"])
			}
			if m["top_logprobs"] != tc.want {
				t.Errorf("top_logprobs = %v, want %v", m["top_logprobs"], tc.want)
			}
			if tc.lp != nil && *tc.lp != off {
				t.Errorf("caller LogProbs mutated to %v", *tc.lp)
			}
			if *req.TopLogProbs != int(tc.want) {
				t.Errorf("caller TopLogProbs mutated to %v", *req.TopLogProbs)
			}
			if tc.name == "only top_logprobs 5" && req.LogProbs != nil {
				t.Errorf("caller LogProbs nil pointer replaced")
			}
		})
	}
}

// Target 3: top_logprobs outside OpenAI's documented [0,20] range must be clamped or omitted
// instead of forwarded to trigger an upstream 400.
func TestR228ChatTopLogProbsRangeBounds(t *testing.T) {
	t.Run("count above 20 clamped to 20", func(t *testing.T) {
		n := 50
		req := &ir.Request{
			Model:       "gpt-4o",
			TopLogProbs: &n,
			Messages:    []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
		}
		m, _ := waveVEncodeChat(t, req)
		if m["top_logprobs"] != float64(20) {
			t.Errorf("top_logprobs=50 forwarded unclamped: got %v, want 20", m["top_logprobs"])
		}
		if m["logprobs"] != true {
			t.Errorf("clamped top_logprobs requires logprobs:true, got %v", m["logprobs"])
		}
	})
	t.Run("Responses wire top_logprobs 50 clamped on Chat upstream", func(t *testing.T) {
		in, _ := codec.Inbound("responses")
		req, err := in.DecodeRequest([]byte(`{"model":"gpt-4o","input":"hi","top_logprobs":50}`))
		if err != nil {
			t.Fatal(err)
		}
		m, _ := waveVEncodeChat(t, req)
		if m["top_logprobs"] != float64(20) {
			t.Errorf("Responses top_logprobs=50 -> Chat got %v, want 20 (body %v)", m["top_logprobs"], m)
		}
	})
	t.Run("negative count omitted", func(t *testing.T) {
		n := -3
		req := &ir.Request{
			Model:       "gpt-4o",
			TopLogProbs: &n,
			Messages:    []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
		}
		m, _ := waveVEncodeChat(t, req)
		if v, ok := m["top_logprobs"]; ok {
			t.Errorf("negative top_logprobs must be omitted, got %v (body %v)", v, m)
		}
	})
}
