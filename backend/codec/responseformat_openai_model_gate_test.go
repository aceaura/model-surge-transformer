package codec

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR181UnsupportedModelsDowngradeToJSONObject(t *testing.T) {
	unsupported := []string{"gpt-4o-2024-05-13", "gpt-4-turbo", "gpt-4-turbo-2024-04-09", "gpt-3.5-turbo-0125", "gpt-4-0613"}
	supported := []string{"gpt-4o-2024-08-06", "gpt-4o-mini", "gpt-4o", "gpt-4.1", "gpt-5", "m", ""}
	schema := `{"type":"object","properties":{"x":{"type":"string"}},"required":["x"]}`
	ic, _ := Inbound("chat_completions")
	oc, _ := Outbound(ProtocolChatCompletions)

	for _, model := range unsupported {
		irReq, err := ic.DecodeRequest([]byte(`{"model":"m","messages":[{"role":"user","content":"Make something"}]}`))
		if err != nil {
			t.Fatal(err)
		}
		irReq.Model = model
		irReq.ResponseFormat = &ir.ResponseFormat{Kind: ir.ResponseFormatSchema, Name: "X", Schema: schema}
		body, notes, err := oc.(LossyEncoder).EncodeRequestLossy(irReq)
		if err != nil {
			t.Fatalf("%s: %v", model, err)
		}
		var m map[string]any
		json.Unmarshal(body, &m)
		rf := m["response_format"].(map[string]any)
		if rf["type"] != "json_object" {
			t.Errorf("model %s response_format.type=%v, want json_object", model, rf["type"])
		}
		joined := strings.Join(notes, "\n")
		if !strings.Contains(joined, "replaced response_format schema") {
			t.Errorf("model %s missing loss note, got %v", model, notes)
		}
		if !strings.Contains(strings.ToLower(string(body)), "json") {
			t.Errorf("outbound body lacks json instruction: %s", body)
		}
	}

	for _, model := range supported {
		irReq, _ := ic.DecodeRequest([]byte(`{"model":"m","messages":[{"role":"user","content":"Make something"}]}`))
		irReq.Model = model
		irReq.ResponseFormat = &ir.ResponseFormat{Kind: ir.ResponseFormatSchema, Name: "X", Schema: schema}
		body, notes, err := oc.(LossyEncoder).EncodeRequestLossy(irReq)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		json.Unmarshal(body, &m)
		rf := m["response_format"].(map[string]any)
		if rf["type"] != "json_schema" {
			t.Errorf("supported model %q wrongly downgraded: %s", model, body)
		}
		for _, n := range notes {
			if strings.Contains(n, "replaced response_format schema") {
				t.Errorf("unexpected downgrade note for %q: %s", model, n)
			}
		}
	}
}

func TestR181DowngradeInstructionPositionAndExistingJSON(t *testing.T) {
	ic, _ := Inbound("chat_completions")
	oc, _ := Outbound(ProtocolResponses)
	irReq, _ := ic.DecodeRequest([]byte(`{"model":"m","messages":[{"role":"user","content":"Return JSON please"}]}`))
	irReq.Model = "gpt-4-turbo"
	irReq.ResponseFormat = &ir.ResponseFormat{Kind: ir.ResponseFormatSchema, Name: "X", Schema: `{"type":"object"}`}
	body, _, err := oc.(LossyEncoder).EncodeRequestLossy(irReq)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	json.Unmarshal(body, &m)
	if ins, ok := m["instructions"]; ok && ins != nil {
		t.Errorf("instructions should not be inserted when context already has JSON: %v", m)
	}
	tf := m["text"].(map[string]any)
	if tf["format"].(map[string]any)["type"] != "json_object" {
		t.Errorf("responses text.format not json_object: %s", body)
	}
}

func TestR181LossSeverityIsLoss(t *testing.T) {
	oc, _ := Outbound(ProtocolChatCompletions)
	irReq := &ir.Request{Model: "gpt-4o-2024-05-13", ResponseFormat: &ir.ResponseFormat{Kind: ir.ResponseFormatSchema, Name: "X", Schema: `{"type":"object","properties":{"x":{"type":"string"}}}`}}
	_, notes, err := oc.(LossyEncoder).EncodeRequestLossy(irReq)
	if err != nil {
		t.Fatal(err)
	}
	diags := DiagnosticsFromNotes(notes, "chat_completions", "chat_completions", Stage(""))
	if !HasLoss(diags) {
		t.Errorf("expected SeverityLoss diagnostics for downgrade, got %v", notes)
	}
}
