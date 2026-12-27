package anthropic_test

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

type r218WireToolBlock struct {
	Type  string         `json:"type"`
	ID    string         `json:"id"`
	Name  string         `json:"name"`
	Input map[string]any `json:"input"`
}

func r218AssertValidToolUseBlocks(t *testing.T, raw []byte, wantCount int) {
	t.Helper()
	var w struct {
		Content []r218WireToolBlock `json:"content"`
	}
	if err := json.Unmarshal(raw, &w); err != nil {
		t.Fatalf("unmarshal anthropic body: %v\n%s", err, raw)
	}
	var tools []r218WireToolBlock
	for _, b := range w.Content {
		if b.Type == "tool_use" {
			tools = append(tools, b)
		}
	}
	if len(tools) != wantCount {
		t.Fatalf("tool_use count = %d, want %d\nbody: %s", len(tools), wantCount, raw)
	}
	seenID := map[string]bool{}
	for i, tb := range tools {
		if tb.Name == "" {
			t.Errorf("tool_use[%d] missing required name key\nbody: %s", i, raw)
		}
		if tb.ID == "" {
			t.Errorf("tool_use[%d] missing required id key\nbody: %s", i, raw)
		} else if seenID[tb.ID] {
			t.Errorf("tool_use[%d] duplicate id %q\nbody: %s", i, tb.ID, raw)
		}
		seenID[tb.ID] = true
		if tb.Input == nil {
			t.Errorf("tool_use[%d] missing input object\nbody: %s", i, raw)
		}
	}
}

func TestR218AnthropicEncodeResponseBackfillsToolHeaders(t *testing.T) {
	// End-to-end: Responses non-stream function_call without usable name -> Anthropic.
	for _, nameField := range []string{`,"name":""`, ``} {
		srcBody := `{"id":"resp_fn","object":"response","created_at":1700000000,"model":"gpt-5","status":"completed","output":[{"type":"function_call","id":"fc_1","call_id":"call_f1"` + nameField + `,"arguments":"{\"x\":1}"},{"type":"function_call","id":"fc_2","call_id":"call_f2"` + nameField + `,"arguments":"{}"}]}`
		oc, ok := codec.Outbound("responses")
		if !ok {
			t.Fatal("responses outbound missing")
		}
		irResp, _, err := oc.(codec.LossyResponseDecoder).DecodeResponseLossy([]byte(srcBody))
		if err != nil {
			t.Fatalf("decode responses: %v", err)
		}
		ic, ok := codec.Inbound("anthropic")
		if !ok {
			t.Fatal("anthropic inbound missing")
		}
		out, _, err := ic.(codec.LossyResponseEncoder).EncodeResponseLossy(irResp)
		if err != nil {
			t.Fatalf("encode anthropic: %v", err)
		}
		r218AssertValidToolUseBlocks(t, out, 2)
	}

	// Direct IR with empty name and empty id must also produce valid Anthropic tool_use.
	direct := &ir.Response{
		ID: "msg_direct", Model: "m",
		StopReason: ir.StopToolUse,
		Content: []ir.Block{
			{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "", Name: "", Input: `{}`}},
			{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "keep_id", Name: "keep_name", Input: `{"a":2}`}},
		},
	}
	out, err := r218ICEncode(t, direct)
	if err != nil {
		t.Fatalf("EncodeResponse direct: %v", err)
	}
	r218AssertValidToolUseBlocks(t, out, 2)
	var w struct {
		Content []r218WireToolBlock `json:"content"`
	}
	_ = json.Unmarshal(out, &w)
	if w.Content[1].Name != "keep_name" || w.Content[1].ID != "keep_id" {
		t.Fatalf("existing non-empty name/id must be preserved verbatim: %s", out)
	}
}

func r218ICEncode(t *testing.T, r *ir.Response) ([]byte, error) {
	t.Helper()
	ic, _ := codec.Inbound("anthropic")
	return ic.EncodeResponse(r)
}
