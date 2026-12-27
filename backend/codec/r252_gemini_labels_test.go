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

const r248ubGeminiLabelsBody = `{
  "contents": [{"role": "user", "parts": [{"text": "hello labels"}]}],
  "labels": {"team": "team-vision-42", "env": "prod"}
}`

func r248ubDecodeGemini(t *testing.T, body string) *ir.Request {
	t.Helper()
	ic, ok := codec.Inbound("gemini")
	if !ok {
		t.Fatal("gemini inbound missing")
	}
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("gemini DecodeRequest: %v", err)
	}
	return req
}

func r248ubEncodeMap(t *testing.T, proto string, req *ir.Request) map[string]any {
	t.Helper()
	oc, ok := codec.Outbound(proto)
	if !ok {
		t.Fatalf("outbound %q missing", proto)
	}
	body, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("%s EncodeRequest: %v", proto, err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("unmarshal %s body: %v", proto, err)
	}
	return m
}

func TestR248UBGeminiLabelsRoundTrip(t *testing.T) {
	req := r248ubDecodeGemini(t, r248ubGeminiLabelsBody)
	cloned := req.Clone()
	m := r248ubEncodeMap(t, "gemini", cloned)
	labels, ok := m["labels"].(map[string]any)
	if !ok {
		t.Fatalf("gemini re-encoded body lost top-level labels: %+v", m)
	}
	if labels["team"] != "team-vision-42" || labels["env"] != "prod" {
		t.Fatalf("labels values changed on roundtrip: %+v", labels)
	}
	if gc, ok := m["generationConfig"].(map[string]any); ok {
		if _, nested := gc["labels"]; nested {
			t.Fatalf("labels wrongly placed inside generationConfig: %+v", gc)
		}
	}
	// Mutating the clone's labels map after decode must not be shared with another clone's map state.
	oc, _ := codec.Outbound("gemini")
	if lo, ok := oc.(codec.LossyEncoder); ok {
		body, notes, err := lo.EncodeRequestLossy(cloned)
		if err != nil {
			t.Fatalf("gemini EncodeRequestLossy: %v", err)
		}
		for _, n := range notes {
			if strings.Contains(n, "labels") {
				t.Fatalf("gemini same-family labels emitted loss note: %s (%s)", n, body)
			}
		}
	}
}

func TestR248UBGeminiLabelsCrossFamilyNote(t *testing.T) {
	req := r248ubDecodeGemini(t, r248ubGeminiLabelsBody)
	for _, target := range []string{"chat_completions", "responses", "anthropic"} {
		oc, _ := codec.Outbound(target)
		notes := strings.Join(codec.DescribeLossy(req, target, oc.Caps()), "; ")
		if !strings.Contains(notes, "labels") || !strings.Contains(notes, "dropped") {
			t.Errorf("%s: expected dropped labels loss note, got: %s", target, notes)
		}
		if strings.Contains(notes, "team-vision-42") {
			t.Errorf("%s: loss note echoed client label value: %s", target, notes)
		}
	}
	gemOC, _ := codec.Outbound("gemini")
	if notes := strings.Join(codec.DescribeLossy(req, "gemini", gemOC.Caps()), "; "); strings.Contains(notes, "labels") {
		t.Errorf("gemini target must not report labels dropped: %s", notes)
	}
}

func TestR248UBPositiveGeminiWithoutLabelsUnchanged(t *testing.T) {
	req := r248ubDecodeGemini(t, `{"contents":[{"role":"user","parts":[{"text":"plain"}]}]}`)
	m := r248ubEncodeMap(t, "gemini", req)
	if _, ok := m["labels"]; ok {
		t.Fatalf("labels key invented when absent: %+v", m)
	}
	for _, target := range []string{"chat_completions", "responses", "anthropic", "gemini"} {
		oc, _ := codec.Outbound(target)
		for _, n := range codec.DescribeLossy(req, target, oc.Caps()) {
			if strings.Contains(n, "labels") {
				t.Errorf("%s: unexpected labels note when labels absent: %s", target, n)
			}
		}
	}
}

func TestR248UBPositiveGeminiLabelsDoNotPolluteOpenAIMetadata(t *testing.T) {
	req := r248ubDecodeGemini(t, r248ubGeminiLabelsBody)
	for _, target := range []string{"chat_completions", "responses"} {
		m := r248ubEncodeMap(t, target, req)
		if _, ok := m["metadata"]; ok {
			t.Errorf("%s: gemini labels must not be smuggled into OpenAI metadata: %+v", target, m)
		}
	}
}
