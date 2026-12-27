package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR36GeminiToolIDGenerationGate(t *testing.T) {
	const nativeID = "call_ext_1"
	build := func() *ir.Request {
		return &ir.Request{
			Model: "gemini-2.5-pro",
			Messages: []ir.Message{
				{Role: ir.RoleAssistant, Content: []ir.Block{
					{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: nativeID, Name: "read_file", Input: `{"path":"a.go"}`}},
				}},
				{Role: ir.RoleUser, Content: []ir.Block{
					{Type: ir.BlockToolResult, ToolResult: &ir.ToolResult{
						ToolUseID: nativeID, Content: []ir.Block{{Type: ir.BlockText, Text: "ok"}}}},
				}},
			},
		}
	}
	oc, _ := codec.Outbound("gemini")
	lossy := oc.(codec.LossyEncoder)

	type partProbe struct {
		FunctionCall     *struct{ ID, Name string } `json:"functionCall"`
		FunctionResponse *struct{ ID, Name string } `json:"functionResponse"`
	}
	extract := func(body []byte) (fc, fr partProbe) {
		var w struct {
			Contents []struct {
				Parts []partProbe `json:"parts"`
			} `json:"contents"`
		}
		if err := json.Unmarshal(body, &w); err != nil {
			t.Fatal(err)
		}
		for _, c := range w.Contents {
			for _, p := range c.Parts {
				if p.FunctionCall != nil {
					fc = p
				}
				if p.FunctionResponse != nil {
					fr = p
				}
			}
		}
		return
	}

	for _, model := range []string{"gemini-2.5-pro", "gemini-2.0-flash", "gemini-1.5-flash", "models/gemini-2.5-flash", "gemini-pro"} {
		t.Run(model, func(t *testing.T) {
			req := build()
			req.Model = model
			body, notes, err := lossy.EncodeRequestLossy(req)
			if err != nil {
				t.Fatal(err)
			}
			fc, fr := extract(body)
			if fc.FunctionCall == nil || fc.FunctionCall.ID != "" {
				t.Errorf("低于 3 代仍写了 functionCall.id: %+v", fc.FunctionCall)
			}
			if fr.FunctionResponse == nil || fr.FunctionResponse.ID != "" {
				t.Errorf("低于 3 代仍写了 functionResponse.id: %+v", fr.FunctionResponse)
			}
			if fr.FunctionResponse == nil || fr.FunctionResponse.Name != "read_file" {
				t.Errorf("省略 id 后 functionResponse.name 未按 IR ID 查到: %+v", fr.FunctionResponse)
			}
			if note := strings.Join(notes, "\n"); !strings.Contains(note, "rewrote tool call id") {
				t.Errorf("缺少 rewrote tool call id 注记: %v", notes)
			} else {
				diags := codec.DiagnosticsFromNotes(notes, "chat_completions", "gemini", codec.StageEncodeRequest)
				if codec.HasLoss(diags) {
					t.Errorf("对称省略 id 属无损改写，不应报有损: %v", diags)
				}
			}
			// EncodeRequest 与 EncodeRequestLossy 请求体逐字节一致。
			plain, err := oc.EncodeRequest(req)
			if err != nil || string(plain) != string(body) {
				t.Errorf("EncodeRequest 与 Lossy 请求体不一致: %v", err)
			}
			// 调用方 IR 保留原 ID。
			if req.Messages[0].Content[0].ToolUse.ID != nativeID || req.Messages[1].Content[0].ToolResult.ToolUseID != nativeID {
				t.Errorf("IR 原 ID 被清空，影响换目标重试")
			}
		})
	}

	for _, model := range []string{"gemini-3-pro-preview", "models/gemini-3-flash"} {
		req := build()
		req.Model = model
		body, notes, err := lossy.EncodeRequestLossy(req)
		if err != nil {
			t.Fatal(err)
		}
		fc, fr := extract(body)
		if fc.FunctionCall == nil || fc.FunctionCall.ID != nativeID || fr.FunctionResponse == nil || fr.FunctionResponse.ID != nativeID {
			t.Errorf("%s 应保留 functionCall/functionResponse.id: %s", model, body)
		}
		if strings.Contains(strings.Join(notes, "\n"), "rewrote tool call id") {
			t.Errorf("%s 不应产生省略 id 注记: %v", model, notes)
		}
	}
}
