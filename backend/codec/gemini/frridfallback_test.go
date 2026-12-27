package gemini_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func encodeGeminiRoundTrip(t *testing.T, src string) (map[string]any, []string) {
	t.Helper()
	ic, ok := codec.Inbound("gemini")
	if !ok {
		t.Fatal("gemini inbound missing")
	}
	oc, ok := codec.Outbound("gemini")
	if !ok {
		t.Fatal("gemini outbound missing")
	}
	req, err := ic.DecodeRequest([]byte(src))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	req.Model = "gemini-3-pro-preview"
	sanNotes := ir.Sanitize(req)
	body, notes, err := oc.(codec.LossyEncoder).EncodeRequestLossy(req)
	notes = append(notes, sanNotes...)
	if err != nil {
		t.Fatalf("EncodeRequestLossy: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("unmarshal wire body: %v", err)
	}
	return m, notes
}

func TestGeminiFunctionResponseUnknownIDFallsBackToNameFIFO(t *testing.T) {
	m, notes := encodeGeminiRoundTrip(t, `{"contents":[{"role":"user","parts":[{"text":"weather?"}]},{"role":"model","parts":[{"functionCall":{"id":"call_1","name":"get_weather","args":{"city":"SF"}}}]},{"role":"user","parts":[{"functionResponse":{"id":"stale_or_foreign","name":"get_weather","response":{"output":"sunny"}}}]}]}`)
	contents := m["contents"].([]any)
	if len(contents) != 3 {
		t.Fatalf("expected 3 contents, got %d: %+v notes=%v", len(contents), contents, notes)
	}
	c1 := contents[1].(map[string]any)
	p1 := c1["parts"].([]any)[0].(map[string]any)
	fc, ok := p1["functionCall"].(map[string]any)
	if !ok || fc["name"] != "get_weather" {
		t.Fatalf("expected model functionCall preserved, got %+v", p1)
	}
	c2 := contents[2].(map[string]any)
	p2 := c2["parts"].([]any)[0].(map[string]any)
	fr, ok := p2["functionResponse"].(map[string]any)
	if !ok {
		t.Fatalf("expected user functionResponse preserved, got %+v", p2)
	}
	if fr["id"] != nil && fr["id"] != "call_1" {
		t.Fatalf("expected functionResponse paired with call_1, got id=%v", fr["id"])
	}

	// 并行同名两个调用：第一个 FR 带未知 id 配给 a，第二个带匹配 id 配给 b。
	m2, notes2 := encodeGeminiRoundTrip(t, `{"contents":[{"role":"model","parts":[{"functionCall":{"id":"a","name":"f","args":{}}},{"functionCall":{"id":"b","name":"f","args":{}}}]},{"role":"user","parts":[{"functionResponse":{"id":"unknown","name":"f","response":{"output":"r1"}}},{"functionResponse":{"id":"b","name":"f","response":{"output":"r2"}}}]}]}`)
	cs2 := m2["contents"].([]any)
	if len(cs2) != 2 {
		t.Fatalf("parallel case: expected 2 contents, got %d notes=%v", len(cs2), notes2)
	}
	frParts := cs2[1].(map[string]any)["parts"].([]any)
	id0 := frParts[0].(map[string]any)["functionResponse"].(map[string]any)["id"]
	id1 := frParts[1].(map[string]any)["functionResponse"].(map[string]any)["id"]
	if id0 != "a" || id1 != "b" {
		t.Fatalf("expected FIFO pair a then exact pair b, got %v, %v", id0, id1)
	}

	// 真孤儿：没有同名未应答调用时仍保留原 id 交给 Sanitize 降级留痕。
	_, notes3 := encodeGeminiRoundTrip(t, `{"contents":[{"role":"user","parts":[{"text":"hi"}]},{"role":"user","parts":[{"functionResponse":{"id":"call_x","name":"grep","response":{"output":"out"}}}]}]}`)
	hasOrphan := false
	for _, n := range notes3 {
		if len(n) >= 18 && (containsSub(n, `orphan tool_result "call_x"`)) {
			hasOrphan = true
		}
	}
	if !hasOrphan {
		t.Fatalf("expected true orphan still reported by Sanitize, got notes=%v", notes3)
	}
}

func containsSub(s, sub string) bool {
	return strings.Contains(s, sub)
}
