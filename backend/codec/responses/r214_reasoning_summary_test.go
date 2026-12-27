package responses_test

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
)

func r214EncodeInbound(t *testing.T, in string) []map[string]any {
	t.Helper()
	ic, ok := codec.Inbound("responses")
	if !ok {
		t.Fatal("no responses inbound codec")
	}
	req, err := ic.DecodeRequest([]byte(in))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	oc, ok := codec.Outbound("responses")
	if !ok {
		t.Fatal("no responses outbound codec")
	}
	out, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("EncodeRequest: %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(out, &body); err != nil {
		t.Fatalf("unmarshal body: %v", err)
	}
	items, ok := body["input"].([]any)
	if !ok {
		t.Fatalf("input is not array: %v", body["input"])
	}
	var res []map[string]any
	for _, it := range items {
		if m, ok := it.(map[string]any); ok && m["type"] == "reasoning" {
			res = append(res, m)
		}
	}
	return res
}

func TestR214EncryptedOnlyReasoningWritesEmptySummary(t *testing.T) {
	res := r214EncodeInbound(t, `{"model":"gpt-5","input":[{"type":"reasoning","id":"rs_1","summary":[],"encrypted_content":"gAAAA_blob"},{"role":"user","content":[{"type":"input_text","text":"hi"}]}]}`)
	if len(res) != 1 {
		t.Fatalf("reasoning items = %d, want 1: %v", len(res), res)
	}
	r := res[0]
	raw, present := r["summary"]
	if !present {
		t.Fatalf("reasoning item missing required summary key: %v", r)
	}
	arr, ok := raw.([]any)
	if !ok || len(arr) != 0 {
		t.Fatalf("summary = %v, want empty array", raw)
	}
	if r["id"] != "rs_1" {
		t.Fatalf("id = %v, want rs_1 preserved when encrypted_content present", r["id"])
	}
	if r["encrypted_content"] != "gAAAA_blob" {
		t.Fatalf("encrypted_content = %v", r["encrypted_content"])
	}
}

func TestR214NonEmptySummaryUnchanged(t *testing.T) {
	res := r214EncodeInbound(t, `{"model":"gpt-5","input":[{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"sum line"}],"encrypted_content":"gAAAA_enc2"}]}`)
	if len(res) != 1 {
		t.Fatalf("reasoning items = %d, want 1", len(res))
	}
	r := res[0]
	arr, ok := r["summary"].([]any)
	if !ok || len(arr) != 1 {
		t.Fatalf("summary = %v, want 1 summary_text", r["summary"])
	}
	first, _ := arr[0].(map[string]any)
	if first["type"] != "summary_text" || first["text"] != "sum line" {
		t.Fatalf("summary[0] = %v", first)
	}
	if _, hasContent := r["content"]; hasContent {
		t.Fatalf("unexpected content channel written: %v", r)
	}
}
