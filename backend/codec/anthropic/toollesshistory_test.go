package anthropic

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestAnthropicToolHistoryWithoutToolsDeclaresPlaceholder(t *testing.T) {
	mkReq := func() *ir.Request {
		return &ir.Request{
			Model: "claude-sonnet-4-5",
			ToolChoice: &ir.ToolChoice{Mode: ir.ToolChoiceAny},
			Messages: []ir.Message{
				{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "run ls"}}},
				{Role: ir.RoleAssistant, Content: []ir.Block{{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "call_1", Name: "ls", Input: "{}"}}}},
				{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockToolResult, ToolResult: &ir.ToolResult{ToolUseID: "call_1", Content: []ir.Block{{Type: ir.BlockText, Text: "a.txt"}}}}}},
			},
		}
	}
	req := mkReq()
	body, _, err := (outboundCodec{}).EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy: %v", err)
	}
	var w struct {
		Tools []struct {
			Name        string          `json:"name"`
			InputSchema json.RawMessage `json:"input_schema"`
		} `json:"tools"`
		ToolChoice map[string]any `json:"tool_choice"`
		Messages   []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal(body, &w); err != nil {
		t.Fatal(err)
	}
	if len(w.Tools) != 1 || w.Tools[0].Name != "dummy_tool" {
		t.Fatalf("expected dummy_tool declaration, got tools=%v body=%s", w.Tools, body)
	}
	var schema map[string]any
	if err := json.Unmarshal(w.Tools[0].InputSchema, &schema); err != nil || schema["type"] != "object" {
		t.Fatalf("dummy_tool input_schema must be object schema, got %s (err=%v)", w.Tools[0].InputSchema, err)
	}
	if w.ToolChoice != nil {
		t.Fatalf("tool_choice must not be forced after dummy tool injection, got %v", w.ToolChoice)
	}
	if len(w.Messages) != 3 || !strings.Contains(string(body), `"tool_use"`) || !strings.Contains(string(body), `"tool_result"`) {
		t.Fatalf("history tool blocks must be preserved: %s", body)
	}
	if len(req.Tools) != 0 {
		t.Fatalf("caller req must not be mutated, Tools len=%d", len(req.Tools))
	}

	// Pure text history without tools must NOT inject dummy_tool.
	plain := &ir.Request{Model: "claude-sonnet-4-5", Messages: []ir.Message{
		{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}},
	}}
	pb, err := (outboundCodec{}).EncodeRequest(plain)
	if err != nil {
		t.Fatal(err)
	}
	var pw map[string]any
	json.Unmarshal(pb, &pw)
	if _, ok := pw["tools"]; ok {
		t.Fatalf("pure text request must not get dummy tools: %s", pb)
	}

	// Declared tools present: no extra dummy_tool appended.
	withTools := mkReq()
	withTools.Tools = []ir.Tool{{Name: "real_tool", Schema: `{"type":"object"}`}}
	wb, err := (outboundCodec{}).EncodeRequest(withTools)
	if err != nil {
		t.Fatal(err)
	}
	var ww struct {
		Tools []map[string]any `json:"tools"`
	}
	json.Unmarshal(wb, &ww)
	if len(ww.Tools) != 1 || ww.Tools[0]["name"] != "real_tool" {
		t.Fatalf("declared tools must be kept as-is, got %s", wb)
	}
}
