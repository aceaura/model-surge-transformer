package codec_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

const (
	r230PNG1 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
	r230PNG2 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8AARQIAAMfMAhcAAAAASUVORK5CYII="
)

func r230ToolResultMsg(id string, media []ir.Block) ir.Message {
	content := []ir.Block{{Type: ir.BlockText, Text: "capture output for " + id}}
	content = append(content, media...)
	return ir.Message{Role: ir.RoleUser, Content: []ir.Block{{
		Type: ir.BlockToolResult,
		ToolResult: &ir.ToolResult{
			ToolUseID: id,
			Content:   content,
		},
	}}}
}

func r230ImageBlock(data string) ir.Block {
	return ir.Block{Type: ir.BlockImage, Media: &ir.Media{MediaType: "image/png", Data: data}}
}

// Two consecutive user tool_result messages (not merged because callers may use
// EncodeRequest/ShapeRequest directly or preserve AudioID): media from the first
// must not split the tool-result run before the second tool_result.
func TestR230XToolMediaDeferredUntilEndOfToolRun(t *testing.T) {
	req := &ir.Request{Model: "gpt-4.1", Messages: []ir.Message{
		{Role: ir.RoleAssistant, Content: []ir.Block{
			{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "toolu_01WxYzAbCd", Name: "take_screenshot", Input: `{}`}},
			{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "toolu_02AbCdEfGh", Name: "take_screenshot", Input: `{}`}},
		}},
		r230ToolResultMsg("toolu_01WxYzAbCd", []ir.Block{r230ImageBlock(r230PNG1)}),
		r230ToolResultMsg("toolu_02AbCdEfGh", []ir.Block{r230ImageBlock(r230PNG2)}),
	}}
	caps := codec.Capabilities{ToolResultTextOnly: true, Tools: true, Images: true}
	codec.ShapeRequest(req, "probe", caps)

	if len(req.Messages) != 4 {
		t.Fatalf("message count = %d, want 4 (assistant + two adjacent tool_result user turns + one merged media user turn); got roles/blocks: %+v", len(req.Messages), req.Messages)
	}
	if req.Messages[1].Content[0].Type != ir.BlockToolResult || req.Messages[1].Content[0].ToolResult.ToolUseID != "toolu_01WxYzAbCd" {
		t.Fatalf("messages[1] should be tool_result toolu_01WxYzAbCd, got %+v", req.Messages[1])
	}
	if req.Messages[2].Content[0].Type != ir.BlockToolResult || req.Messages[2].Content[0].ToolResult.ToolUseID != "toolu_02AbCdEfGh" {
		t.Fatalf("messages[2] should still be tool_result toolu_02AbCdEfGh (media must not split the tool run), got %+v", req.Messages[2])
	}
	last := req.Messages[3]
	if last.Role != ir.RoleUser || len(last.Content) != 2 {
		t.Fatalf("messages[3] should be one user turn with 2 media blocks, got %+v", last)
	}
	if !bytes.Equal([]byte(last.Content[0].Media.Data), []byte(r230PNG1)) ||
		!bytes.Equal([]byte(last.Content[1].Media.Data), []byte(r230PNG2)) {
		t.Fatalf("media order not preserved in merged user turn: %+v", last.Content)
	}
}

// End-to-end Chat wire check: every role=tool message for a parallel assistant
// tool_calls turn must stay contiguous immediately after that assistant turn.
// Also covers a text-only tool result inside the run keeping the run open.
func TestR230XToolMediaChatWireToolAdjacencyAcrossRun(t *testing.T) {
	req := &ir.Request{Model: "gpt-4.1", Messages: []ir.Message{
		{Role: ir.RoleAssistant, Content: []ir.Block{
			{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "callWx9kLm2pQ7", Name: "read_screen", Input: `{}`}},
			{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "callLm2pQ7Wx9k", Name: "read_clipboard", Input: `{}`}},
		}},
		r230ToolResultMsg("callWx9kLm2pQ7", []ir.Block{r230ImageBlock(r230PNG1)}),
		{Role: ir.RoleUser, Content: []ir.Block{{
			Type: ir.BlockToolResult,
			ToolResult: &ir.ToolResult{ToolUseID: "callLm2pQ7Wx9k", Content: []ir.Block{
				{Type: ir.BlockText, Text: "plain text clipboard"},
			}},
		}}},
		{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "Summarize both results."}}},
	}}
	oc, ok := codec.Outbound("chat_completions")
	if !ok {
		t.Fatal("chat_completions outbound missing")
	}
	body, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("EncodeRequest: %v", err)
	}
	var wire struct {
		Messages []struct {
			Role       string `json:"role"`
			ToolCallID string `json:"tool_call_id"`
			Content    any    `json:"content"`
			ToolCalls  []struct {
				ID string `json:"id"`
			} `json:"tool_calls"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		t.Fatalf("decode wire body: %v", err)
	}
	if len(wire.Messages) != 5 {
		t.Fatalf("chat wire message count = %d, want 5: %s", len(wire.Messages), body)
	}
	if wire.Messages[0].Role != "assistant" || len(wire.Messages[0].ToolCalls) != 2 {
		t.Fatalf("messages[0] should be assistant with 2 tool_calls: %s", body)
	}
	if wire.Messages[1].Role != "tool" || wire.Messages[1].ToolCallID != "callWx9kLm2pQ7" ||
		wire.Messages[2].Role != "tool" || wire.Messages[2].ToolCallID != "callLm2pQ7Wx9k" {
		t.Fatalf("tool messages were split apart by hoisted media (breaks OpenAI role=tool adjacency rule): %s", body)
	}
	if wire.Messages[3].Role != "user" {
		t.Fatalf("messages[3] should be the hoisted media user turn, got %q: %s", wire.Messages[3].Role, body)
	}
	// Check image data is in the merged media turn (messages[3]), before the trailing user text turn.
	var full struct {
		Messages []json.RawMessage `json:"messages"`
	}
	if err := json.Unmarshal(body, &full); err != nil {
		t.Fatalf("decode raw messages: %v", err)
	}
	if !bytes.Contains(full.Messages[3], []byte(r230PNG1)) {
		t.Fatalf("hoisted screenshot missing from media user turn: %s", body)
	}
	if !bytes.Contains(full.Messages[4], []byte("Summarize both results.")) {
		t.Fatalf("trailing user instruction should remain its own turn after media: %s", body)
	}
}

// Positive control: single tool_result with media keeps the established
// 3-message shape and the existing loss note.
func TestR230XControlSingleToolResultMediaUnchanged(t *testing.T) {
	req := &ir.Request{Model: "m", Messages: []ir.Message{
		{Role: ir.RoleAssistant, Content: []ir.Block{
			{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "toolu_01WxYzAbCd", Name: "take_screenshot", Input: `{}`}},
		}},
		r230ToolResultMsg("toolu_01WxYzAbCd", []ir.Block{r230ImageBlock(r230PNG1)}),
	}}
	caps := codec.Capabilities{ToolResultTextOnly: true, Tools: true, Images: true}
	notes := codec.ShapeRequest(req, "probe", caps)
	if len(req.Messages) != 3 {
		t.Fatalf("message count = %d, want 3", len(req.Messages))
	}
	if len(req.Messages[2].Content) != 1 || !req.Messages[2].Content[0].Type.IsMedia() {
		t.Fatalf("third message should be the single media block, got %+v", req.Messages[2])
	}
	foundNote := false
	for _, n := range notes {
		if n == codec.ToolResultMediaMovedNote("probe") {
			foundNote = true
		}
	}
	if !foundNote {
		t.Fatalf("expected ToolResultMediaMovedNote in %v", notes)
	}
}
