package codec_test

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

var r287taRestrictedRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
var r287taGeminiRe = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_.:-]{0,127}$`)

func r287taDecodeNS(t *testing.T, namespace, callID string) *ir.Request {
	t.Helper()
	body := `{"model":"gpt-5","input":[` +
		`{"role":"user","content":"weather in Paris?"},` +
		`{"type":"function_call","id":"fc_1","call_id":"` + callID + `","name":"get","namespace":"` + namespace + `","arguments":"{\"city\":\"Paris\"}"},` +
		`{"type":"function_call_output","call_id":"` + callID + `","output":"sunny"}],"tools":[` +
		`{"type":"namespace","name":"` + namespace + `","tools":[{"type":"function","name":"get","description":"weather","parameters":{"type":"object"}}]}]}`
	ic, ok := codec.Inbound("responses")
	if !ok {
		t.Fatal("responses inbound missing")
	}
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	return req
}

func r287taEncodeMap(t *testing.T, proto string, req *ir.Request) (map[string]any, string, []string) {
	t.Helper()
	oc, ok := codec.Outbound(proto)
	if !ok {
		t.Fatalf("outbound %q missing", proto)
	}
	le, ok := oc.(codec.LossyEncoder)
	if !ok {
		t.Fatalf("%s must implement LossyEncoder", proto)
	}
	raw, notes, err := le.EncodeRequestLossy(req.Clone())
	if err != nil {
		t.Fatalf("%s EncodeRequestLossy: %v", proto, err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("%s unmarshal: %v", proto, err)
	}
	return m, string(raw), notes
}

func r287taCollectNames(v any, out *[]string) {
	switch x := v.(type) {
	case map[string]any:
		if s, ok := x["name"].(string); ok {
			*out = append(*out, s)
		}
		for _, sub := range x {
			r287taCollectNames(sub, out)
		}
	case []any:
		for _, sub := range x {
			r287taCollectNames(sub, out)
		}
	}
}

func r287taAllNames(m map[string]any) []string {
	var names []string
	r287taCollectNames(m, &names)
	return names
}

func r287taNoteHas(notes []string, sub string) bool {
	for _, n := range notes {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

func TestR287TANamespaceHistorySyncedToRenamedTool(t *testing.T) {
	for _, proto := range []string{"anthropic", "chat_completions"} {
		m, raw, notes := r287taEncodeMap(t, proto, r287taDecodeNS(t, "weather.v2", "callWx9kLm2pQ7"))
		names := r287taAllNames(m)
		if len(names) != 2 {
			t.Errorf("%s: expected 2 tool name slots (decl + history), got %d in %s", proto, len(names), raw)
		}
		for _, n := range names {
			if n != "weather_v2__get" || !r287taRestrictedRe.MatchString(n) {
				t.Errorf("%s: tool name %q must be rewritten to %q and match restricted charset", proto, n, "weather_v2__get")
			}
		}
		if !r287taNoteHas(notes, "weather_v2__get") {
			t.Errorf("%s: expected rewrite note naming weather_v2__get, got %v", proto, notes)
		}
	}
}

func TestR287TAGeminiLeadingDigitNamespaceSynced(t *testing.T) {
	m, raw, _ := r287taEncodeMap(t, "gemini", r287taDecodeNS(t, "9ns", "callWx9kLm2pQ8"))
	names := r287taAllNames(m)
	if len(names) != 3 {
		t.Errorf("gemini: expected 3 name slots (decl + functionCall + functionResponse), got %d in %s", len(names), raw)
	}
	for _, n := range names {
		if n != "_9ns__get" || !r287taGeminiRe.MatchString(n) {
			t.Errorf("gemini: name %q must equal renamed declaration %q and match gemini pattern", n, "_9ns__get")
		}
	}
}

func TestR287TAPositiveNamespaceControls(t *testing.T) {
	for _, proto := range []string{"anthropic", "chat_completions"} {
		m, _, notes := r287taEncodeMap(t, proto, r287taDecodeNS(t, "weather", "callWx9kLm2pQ9"))
		names := r287taAllNames(m)
		if len(names) != 2 {
			t.Errorf("%s control: expected 2 name slots, got %d: %v", proto, len(names), names)
		}
		for _, n := range names {
			if n != "weather__get" {
				t.Errorf("%s control: name = %q, want weather__get", proto, n)
			}
		}
		if r287taNoteHas(notes, "were rewritten to") {
			t.Errorf("%s control: valid names must not be rewritten, notes=%v", proto, notes)
		}
	}
	// Responses 同族锁：合法命名空间不拆散，input 里仍是裸子名 + namespace。
	rm, _, _ := r287taEncodeMap(t, "responses", r287taDecodeNS(t, "weather", "callWx9kLm2pQa"))
	foundFC := false
	if input, ok := rm["input"].([]any); ok {
		for _, item := range input {
			if im, ok := item.(map[string]any); ok && im["type"] == "function_call" {
				foundFC = true
				if im["name"] != "get" || im["namespace"] != "weather" {
					t.Errorf("responses same-family control: function_call = %v, want name=get namespace=weather", im)
				}
			}
		}
	}
	if !foundFC {
		t.Errorf("responses same-family control: function_call item missing")
	}
}
