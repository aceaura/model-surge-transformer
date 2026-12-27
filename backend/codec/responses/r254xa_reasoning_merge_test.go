package responses_test

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

type r254xaWireItem struct {
	Type             string `json:"type"`
	ID               string `json:"id"`
	EncryptedContent string `json:"encrypted_content"`
	Summary          []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"summary"`
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

func r254xaEncodeNonStream(t *testing.T, body []byte) []r254xaWireItem {
	t.Helper()
	oc, ok := codec.Outbound("responses")
	if !ok {
		t.Fatalf("responses outbound codec missing")
	}
	ic, ok := codec.Inbound("responses")
	if !ok {
		t.Fatalf("responses inbound codec missing")
	}
	resp, err := oc.DecodeResponse(body)
	if err != nil {
		t.Fatalf("DecodeResponse: %v", err)
	}
	out, err := ic.EncodeResponse(resp)
	if err != nil {
		t.Fatalf("EncodeResponse: %v", err)
	}
	var wire struct {
		Output []r254xaWireItem `json:"output"`
	}
	if err := json.Unmarshal(out, &wire); err != nil {
		t.Fatalf("unmarshal encoded response: %v", err)
	}
	return wire.Output
}

func TestR254XADualChannelNonStreamResponseMergesIntoSingleItem(t *testing.T) {
	body := []byte(`{"id":"resp_dual1","object":"response","created_at":1700000000,"status":"completed","model":"gpt-5.1",` +
		`"output":[{"type":"reasoning","id":"rs_1","status":"completed",` +
		`"summary":[{"type":"summary_text","text":"summary line"}],` +
		`"content":[{"type":"reasoning_text","text":"raw chain line"}],` +
		`"encrypted_content":"gAAAA_encrypted_blob"},` +
		`{"type":"message","id":"msg_abc123","role":"assistant","status":"completed",` +
		`"content":[{"type":"output_text","text":"final answer","annotations":[]}]}],` +
		`"usage":{"input_tokens":12,"output_tokens":9,"total_tokens":21}}`)
	items := r254xaEncodeNonStream(t, body)
	var reasoning []r254xaWireItem
	for _, it := range items {
		if it.Type == "reasoning" {
			reasoning = append(reasoning, it)
		}
	}
	if len(reasoning) != 1 {
		t.Fatalf("want 1 reasoning output item after roundtrip, got %d (total items %d)", len(reasoning), len(items))
	}
	r := reasoning[0]
	if r.ID != "rs_1" {
		t.Fatalf("reasoning id = %q, want rs_1", r.ID)
	}
	if r.EncryptedContent != "gAAAA_encrypted_blob" {
		t.Fatalf("encrypted_content = %q, want gAAAA_encrypted_blob", r.EncryptedContent)
	}
	if len(r.Summary) != 1 || r.Summary[0].Text != "summary line" {
		t.Fatalf("summary = %+v, want single summary_text 'summary line'", r.Summary)
	}
	if len(r.Content) != 1 || r.Content[0].Type != "reasoning_text" || r.Content[0].Text != "raw chain line" {
		t.Fatalf("content = %+v, want single reasoning_text 'raw chain line'", r.Content)
	}
}

func TestR254XAPositiveSummaryOnlyAndSeparatedDualChannel(t *testing.T) {
	summaryOnly := r254xaEncodeNonStream(t, []byte(
		`{"id":"resp_s1","object":"response","created_at":1700000000,"status":"completed","model":"gpt-5.1",`+
			`"output":[{"type":"reasoning","id":"rs_sum1","status":"completed",`+
			`"summary":[{"type":"summary_text","text":"sum only"}],"encrypted_content":"gAAAA_sum_only"},`+
			`{"type":"message","id":"msg_s1","role":"assistant","status":"completed",`+
			`"content":[{"type":"output_text","text":"done","annotations":[]}]}],`+
			`"usage":{"input_tokens":5,"output_tokens":3,"total_tokens":8}}`))
	var rsCount int
	for _, it := range summaryOnly {
		if it.Type == "reasoning" {
			rsCount++
			if it.ID != "rs_sum1" || it.EncryptedContent != "gAAAA_sum_only" {
				t.Fatalf("summary-only identity changed: %+v", it)
			}
			if len(it.Summary) != 1 || it.Summary[0].Text != "sum only" {
				t.Fatalf("summary-only summary wrong: %+v", it.Summary)
			}
		}
	}
	if rsCount != 1 {
		t.Fatalf("summary-only reasoning count = %d, want 1", rsCount)
	}

	ic, _ := codec.Inbound("responses")
	out, err := ic.EncodeResponse(&ir.Response{
		ID: "resp_sep", Model: "gpt-5.1", StopReason: ir.StopEndTurn,
		Content: []ir.Block{
			{Type: ir.BlockThinking, Thinking: &ir.Thinking{Text: "s1", ItemID: "rs_sep1"}},
			{Type: ir.BlockText, Text: "interleave"},
			{Type: ir.BlockThinking, Thinking: &ir.Thinking{Text: "c2", ContentChannel: true}},
		},
	})
	if err != nil {
		t.Fatalf("EncodeResponse separated: %v", err)
	}
	var wire struct {
		Output []r254xaWireItem `json:"output"`
	}
	if err := json.Unmarshal(out, &wire); err != nil {
		t.Fatalf("unmarshal separated: %v", err)
	}
	if len(wire.Output) != 3 || wire.Output[0].Type != "reasoning" ||
		wire.Output[1].Type != "message" || wire.Output[2].Type != "reasoning" {
		t.Fatalf("separated continuation must stay a separate reasoning item, got %+v", wire.Output)
	}
	if len(wire.Output[2].Content) != 1 || wire.Output[2].Content[0].Text != "c2" {
		t.Fatalf("separated continuation content wrong: %+v", wire.Output[2].Content)
	}
}
