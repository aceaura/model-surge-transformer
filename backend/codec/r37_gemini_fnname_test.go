package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR37GeminiToolResultNameLookup(t *testing.T) {
	oc, _ := codec.Outbound("gemini")
	lossy := oc.(codec.LossyEncoder)

	t.Run("FIFO 同 id 不覆盖", func(t *testing.T) {
		req := &ir.Request{
			Model: "gemini-2.5-pro",
			Messages: []ir.Message{
				{Role: ir.RoleAssistant, Content: []ir.Block{
					{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "dup", Name: "first_fn", Input: "{}"}},
					{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "dup", Name: "second_fn", Input: "{}"}},
				}},
				{Role: ir.RoleUser, Content: []ir.Block{
					{Type: ir.BlockToolResult, ToolResult: &ir.ToolResult{ToolUseID: "dup", Content: []ir.Block{{Type: ir.BlockText, Text: "r1"}}}},
					{Type: ir.BlockToolResult, ToolResult: &ir.ToolResult{ToolUseID: "dup", Content: []ir.Block{{Type: ir.BlockText, Text: "r2"}}}},
				}},
			},
		}
		body, notes, err := lossy.EncodeRequestLossy(req)
		if err != nil {
			t.Fatal(err)
		}
		got := geminiFRNamesAndTexts(t, body)
		if strings.Join(got.frNames, ",") != "first_fn,second_fn" {
			t.Fatalf("FIFO 名字顺序 = %v, want [first_fn second_fn]", got.frNames)
		}
		if strings.Contains(strings.Join(notes, "\n"), "orphan") {
			t.Fatalf("正常 FIFO 配对不应报孤儿: %v", notes)
		}
	})

	t.Run("孤儿与空名调用降级文本且不拿 id 充当函数名", func(t *testing.T) {
		req := &ir.Request{
			Model: "gemini-2.5-pro",
			Messages: []ir.Message{
				{Role: ir.RoleAssistant, Content: []ir.Block{
					{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "noname_id", Name: "", Input: "{}"}},
				}},
				{Role: ir.RoleUser, Content: []ir.Block{
					{Type: ir.BlockToolResult, ToolResult: &ir.ToolResult{ToolUseID: "call_orphan_123", Content: []ir.Block{{Type: ir.BlockText, Text: "kept-fact-1"}}}},
					{Type: ir.BlockToolResult, ToolResult: &ir.ToolResult{ToolUseID: "noname_id", Content: []ir.Block{{Type: ir.BlockText, Text: "kept-fact-2"}}}},
				}},
			},
		}
		body, notes, err := lossy.EncodeRequestLossy(req)
		if err != nil {
			t.Fatal(err)
		}
		got := geminiFRNamesAndTexts(t, body)
		if len(got.frNames) != 0 {
			t.Fatalf("孤儿/空名结果不应再发 functionResponse: %v\n%s", got.frNames, body)
		}
		joinedText := strings.Join(got.texts, "\n")
		if !strings.Contains(joinedText, "kept-fact-1") || !strings.Contains(joinedText, "kept-fact-2") ||
			!strings.Contains(joinedText, "[tool result for call_orphan_123]") {
			t.Fatalf("孤儿结果内容未以文本保留: %q", joinedText)
		}
		plain, err := oc.EncodeRequest(req)
		if err != nil || string(plain) != string(body) {
			t.Fatalf("EncodeRequest 与 Lossy 请求体不一致: %v", err)
		}
		diags := codec.DiagnosticsFromNotes(notes, "chat_completions", "gemini", codec.StageEncodeRequest)
		if !codec.HasLoss(diags) {
			t.Errorf("孤儿降级文本应报有损注记: notes=%v diags=%+v", notes, diags)
		}
		orphanCount := 0
		for _, n := range notes {
			if strings.HasPrefix(n, "orphan tool_result") {
				orphanCount++
			}
		}
		if orphanCount != 2 {
			t.Errorf("应报 2 条孤儿降级注记, 实得 %d: %v", orphanCount, notes)
		}
		// 原请求未被原地改写。
		if req.Messages[1].Content[0].Type != ir.BlockToolResult {
			t.Errorf("原请求块类型被改了")
		}
	})

	t.Run("正常一对一保留 name", func(t *testing.T) {
		req := &ir.Request{
			Model: "gemini-2.5-pro",
			Messages: []ir.Message{
				{Role: ir.RoleAssistant, Content: []ir.Block{
					{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "t1", Name: "grep", Input: "{}"}},
				}},
				{Role: ir.RoleUser, Content: []ir.Block{
					{Type: ir.BlockToolResult, ToolResult: &ir.ToolResult{ToolUseID: "t1", Content: []ir.Block{{Type: ir.BlockText, Text: "hit"}}}},
				}},
			},
		}
		body, notes, err := lossy.EncodeRequestLossy(req)
		if err != nil {
			t.Fatal(err)
		}
		got := geminiFRNamesAndTexts(t, body)
		if strings.Join(got.frNames, ",") != "grep" {
			t.Fatalf("正常配对 functionResponse.name = %v, want [grep]", got.frNames)
		}
		for _, n := range notes {
			if strings.HasPrefix(n, "orphan ") {
				t.Errorf("正常配对不应报孤儿: %s", n)
			}
		}
	})
}

type geminiFRProbe struct {
	frNames []string
	texts   []string
}

func geminiFRNamesAndTexts(t *testing.T, body []byte) geminiFRProbe {
	t.Helper()
	var w struct {
		Contents []struct {
			Parts []struct {
				Text             string `json:"text"`
				FunctionResponse *struct {
					Name string `json:"name"`
				} `json:"functionResponse"`
			} `json:"parts"`
		} `json:"contents"`
	}
	if err := json.Unmarshal(body, &w); err != nil {
		t.Fatal(err)
	}
	out := geminiFRProbe{}
	for _, c := range w.Contents {
		for _, p := range c.Parts {
			if p.FunctionResponse != nil {
				out.frNames = append(out.frNames, p.FunctionResponse.Name)
			}
			if p.Text != "" {
				out.texts = append(out.texts, p.Text)
			}
		}
	}
	return out
}
