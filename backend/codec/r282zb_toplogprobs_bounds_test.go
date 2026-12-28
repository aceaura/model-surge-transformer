package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
)

func r282zbRoundTrip(t *testing.T, proto, body string) (map[string]any, []string) {
	t.Helper()
	in, ok := codec.Inbound(proto)
	if !ok {
		t.Fatalf("no inbound %s", proto)
	}
	req, err := in.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("decode %s request: %v", proto, err)
	}
	out, ok := codec.Outbound(proto)
	if !ok {
		t.Fatalf("no outbound %s", proto)
	}
	b, notes, err := out.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("encode %s request lossy: %v", proto, err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m, notes
}

func r282zbHasNote(notes []string, sub ...string) bool {
	for _, n := range notes {
		ok := true
		for _, s := range sub {
			if !strings.Contains(n, s) {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func TestR282ZBResponsesTopLogProbsAbove20Clamped(t *testing.T) {
	m, notes := r282zbRoundTrip(t, codec.ProtocolResponses, `{"model":"gpt-4o","input":"hi","top_logprobs":50}`)
	if got, ok := m["top_logprobs"]; !ok || got != float64(20) {
		t.Errorf("Responses top_logprobs got %#v, want 20 (OpenAI valid range 0-20)", m["top_logprobs"])
	}
	if !r282zbHasNote(notes, "replaced top_logprobs") {
		t.Errorf("missing replaced top_logprobs loss note, notes=%v", notes)
	}
}

func TestR282ZBResponsesNegativeTopLogProbsOmitted(t *testing.T) {
	m, notes := r282zbRoundTrip(t, codec.ProtocolResponses, `{"model":"gpt-4o","input":"hi","top_logprobs":-3}`)
	if got, ok := m["top_logprobs"]; ok {
		t.Errorf("Responses negative top_logprobs leaked to wire: %#v, want omitted", got)
	}
	if !r282zbHasNote(notes, "dropped top_logprobs") {
		t.Errorf("missing dropped top_logprobs loss note, notes=%v", notes)
	}
}

func TestR282ZBChatLogProbsFalseOverrideReported(t *testing.T) {
	m, notes := r282zbRoundTrip(t, codec.ProtocolChatCompletions,
		`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}],"logprobs":false,"top_logprobs":5}`)
	if m["logprobs"] != true {
		t.Errorf("Chat logprobs got %#v, want true", m["logprobs"])
	}
	if m["top_logprobs"] != float64(5) {
		t.Errorf("Chat top_logprobs got %#v, want 5", m["top_logprobs"])
	}
	if !r282zbHasNote(notes, "rewrote logprobs") {
		t.Errorf("silent logprobs=false->true override lacks rewrote note, notes=%v", notes)
	}
}

func TestR282ZBChatLogProbsBoundsNotes(t *testing.T) {
	m50, n50 := r282zbRoundTrip(t, codec.ProtocolChatCompletions,
		`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}],"top_logprobs":50}`)
	if m50["top_logprobs"] != float64(20) || m50["logprobs"] != true {
		t.Errorf("Chat top_logprobs=50 wire got %#v logprobs=%#v, want 20/true", m50["top_logprobs"], m50["logprobs"])
	}
	if !r282zbHasNote(n50, "replaced top_logprobs") {
		t.Errorf("Chat clamp 50->20 missing note, notes=%v", n50)
	}

	mNeg, nNeg := r282zbRoundTrip(t, codec.ProtocolChatCompletions,
		`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}],"top_logprobs":-2}`)
	if _, ok := mNeg["top_logprobs"]; ok {
		t.Errorf("Chat negative top_logprobs leaked to wire: %#v", mNeg["top_logprobs"])
	}
	if !r282zbHasNote(nNeg, "dropped top_logprobs") {
		t.Errorf("Chat drop top_logprobs=-2 missing note, notes=%v", nNeg)
	}
}

func TestR282ZBPositiveChatValidTopLogProbsUnchanged(t *testing.T) {
	m, notes := r282zbRoundTrip(t, codec.ProtocolChatCompletions,
		`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}],"logprobs":true,"top_logprobs":5}`)
	if m["top_logprobs"] != float64(5) || m["logprobs"] != true {
		t.Fatalf("valid Chat logprobs changed: %#v", m)
	}
	rm, rnotes := r282zbRoundTrip(t, codec.ProtocolResponses, `{"model":"gpt-4o","input":"hi","top_logprobs":5}`)
	if rm["top_logprobs"] != float64(5) {
		t.Fatalf("valid Responses top_logprobs changed: %#v", rm["top_logprobs"])
	}
	for _, ns := range [][]string{notes, rnotes} {
		if r282zbHasNote(ns, "replaced top_logprobs") || r282zbHasNote(ns, "dropped top_logprobs") || r282zbHasNote(ns, "rewrote logprobs") {
			t.Fatalf("unexpected bounds note on valid request: %v", ns)
		}
	}
}

func TestR282ZBPositiveChatTopLogProbsZeroSwitchBackfill(t *testing.T) {
	m, notes := r282zbRoundTrip(t, codec.ProtocolChatCompletions,
		`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}],"top_logprobs":0}`)
	if m["top_logprobs"] != float64(0) || m["logprobs"] != true {
		t.Fatalf("Chat top_logprobs=0 wire got %#v logprobs=%#v, want 0/true", m["top_logprobs"], m["logprobs"])
	}
	if r282zbHasNote(notes, "replaced top_logprobs") || r282zbHasNote(notes, "dropped top_logprobs") || r282zbHasNote(notes, "rewrote logprobs") {
		t.Fatalf("unexpected bounds note for top_logprobs=0: %v", notes)
	}
}
