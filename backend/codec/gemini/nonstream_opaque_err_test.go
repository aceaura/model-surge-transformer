package gemini

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestNonStreamEncodeOpaqueBlockErrorsLikeStream(t *testing.T) {
	resp := &ir.Response{
		Model: "claude",
		Content: []ir.Block{
			{Type: ir.BlockText, Text: "ok"},
			{Type: ir.BlockOpaque, Opaque: &ir.Opaque{WireType: "web_fetch_tool_result", From: "anthropic", Body: json.RawMessage(`{"type":"web_fetch_tool_result"}`)}},
		},
		StopReason: ir.StopEndTurn,
	}
	body, _, err := (inboundCodec{}).EncodeResponseLossy(resp)
	if err == nil {
		t.Fatalf("EncodeResponseLossy silently dropped BlockOpaque: body=%s", body)
	}
	if body != nil {
		t.Errorf("body should be nil on opaque error, got %s", body)
	}
	if !strings.Contains(err.Error(), "web_fetch_tool_result") || !strings.Contains(err.Error(), "anthropic") {
		t.Errorf("error lacks opaque wire_type/from: %v", err)
	}

	// End-to-end from Anthropic upstream response JSON via Outbound decoder -> Inbound Gemini encoder.
	antRaw := `{"id":"msg_1","type":"message","role":"assistant","model":"claude","stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":5},"content":[{"type":"text","text":"Fetched page summary."},{"type":"web_fetch_tool_result","tool_use_id":"srvtoolu_1","content":{"type":"web_fetch_result","url":"https://example.com/page"}}]}`
	oc, ok := codec.Outbound("anthropic")
	if !ok {
		t.Fatal("anthropic outbound not registered")
	}
	iresp, derr := oc.DecodeResponse([]byte(antRaw))
	if derr != nil {
		t.Fatalf("DecodeResponse anthropic: %v", derr)
	}
	b2, notes, e2 := (inboundCodec{}).EncodeResponseLossy(iresp)
	if e2 == nil || b2 != nil {
		t.Errorf("end-to-end Anthropic web_fetch -> Gemini non-stream should error, got body=%s notes=%v", b2, notes)
	}
}
