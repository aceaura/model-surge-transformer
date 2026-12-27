package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR38ResponsesCallIDFallback(t *testing.T) {
	ic, _ := codec.Inbound("responses")
	oc, _ := codec.Outbound("responses")

	t.Run("退化call_id入站回退itemID且配对同步", func(t *testing.T) {
		body := `{"model":"m","input":[` +
			`{"type":"function_call","id":"fc_turn1_a","call_id":"call_0","name":"f1","arguments":"{}"},` +
			`{"type":"function_call_output","call_id":"call_0","output":"ok1"},` +
			`{"type":"function_call","id":"fc_turn1_b","call_id":"call_1","name":"f2","arguments":"{}"},` +
			`{"type":"function_call_output","id":"out_item_b","call_id":"call_1","output":"ok2"},` +
			`{"type":"custom_tool_call","id":"ctc_x","call_id":"call_2","name":"apply_patch","input":"p"},` +
			`{"type":"custom_tool_call_output","call_id":"call_2","output":"done"}` +
			`]}`
		req, err := ic.DecodeRequest([]byte(body))
		if err != nil {
			t.Fatal(err)
		}
		var uses, results []string
		for _, m := range req.Messages {
			for _, b := range m.Content {
				if b.Type == ir.BlockToolUse && b.ToolUse != nil {
					uses = append(uses, b.ToolUse.ID)
				}
				if b.Type == ir.BlockToolResult && b.ToolResult != nil {
					results = append(results, b.ToolResult.ToolUseID)
				}
			}
		}
		wantU := []string{"fc_turn1_a", "fc_turn1_b", "ctc_x"}
		wantR := []string{"fc_turn1_a", "fc_turn1_b", "ctc_x"}
		if strings.Join(uses, ",") != strings.Join(wantU, ",") || strings.Join(results, ",") != strings.Join(wantR, ",") {
			t.Fatalf("配对 id = uses %v results %v, want %v / %v", uses, results, wantU, wantR)
		}
		if !notesContainPrefix(req.DecodeNotes, "rewrote tool call id") {
			t.Fatalf("应有 rewrote tool call id 注记: %v", req.DecodeNotes)
		}
		diags := codec.DiagnosticsFromNotes(req.DecodeNotes, "responses", "responses", codec.StageDecodeRequest)
		if codec.HasLoss(diags) {
			t.Fatalf("回退属于无损改写, 不应判有损: %+v", diags)
		}
	})

	t.Run("正常call_id优先于条目id", func(t *testing.T) {
		body := `{"model":"m","input":[` +
			`{"type":"function_call","id":"fc_item9","call_id":"call_abcXYZ","name":"f","arguments":"{}"},` +
			`{"type":"function_call_output","call_id":"call_abcXYZ","output":"r"}` +
			`]}`
		req, err := ic.DecodeRequest([]byte(body))
		if err != nil {
			t.Fatal(err)
		}
		if req.Messages[0].Content[0].ToolUse.ID != "call_abcXYZ" {
			t.Fatalf("正常 call_id 不应被替换: %+v", req.Messages[0].Content[0].ToolUse)
		}
		if notesContainPrefix(req.DecodeNotes, "rewrote tool call id") {
			t.Fatalf("正常 call_id 不应报回退注记: %v", req.DecodeNotes)
		}
	})

	t.Run("非流式响应与流式itemAdded同样回退", func(t *testing.T) {
		lrd := oc.(codec.LossyResponseDecoder)
		resp, notes, err := lrd.DecodeResponseLossy([]byte(`{"id":"r1","object":"response","created_at":1,"model":"m","status":"completed",` +
			`"output":[{"type":"function_call","id":"fc_ns1","call_id":"call_0","name":"f","arguments":"{}","status":"completed"}],` +
			`"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`))
		if err != nil {
			t.Fatal(err)
		}
		if resp.Content[0].ToolUse.ID != "fc_ns1" || !notesContainPrefix(notes, "rewrote tool call id") {
			t.Fatalf("非流式响应回退失败: id=%q notes=%v", resp.Content[0].ToolUse.ID, notes)
		}

		dec := oc.NewStreamDecoder()
		evs, err := dec.Feed("response.output_item.added", `{"type":"response.output_item.added","output_index":0,`+
			`"item":{"type":"function_call","id":"fc_st1","call_id":"call_0","name":"f","arguments":""}}`)
		if err != nil {
			t.Fatal(err)
		}
		foundTool := false
		for _, ev := range evs {
			if ev.Type == ir.EvBlockStart && ev.Block != nil && ev.Block.ToolUse != nil {
				foundTool = ev.Block.ToolUse.ID == "fc_st1"
			}
		}
		if !foundTool {
			t.Fatalf("流式 itemAdded 回退失败: %+v", evs)
		}
		if sn, ok := dec.(codec.StreamNotes); !ok || !notesContainPrefix(sn.Notes(), "rewrote tool call id") {
			t.Fatalf("流式回退缺注记")
		}
	})

	t.Run("出站call_id限64字节且剥thought后缀同步结果", func(t *testing.T) {
		longPlain := strings.Repeat("a", 90)
		longSig := "call_" + strings.Repeat("b", 50) + "__thought__" + strings.Repeat("c", 60)
		req := &ir.Request{
			Model: "m",
			Messages: []ir.Message{
				{Role: ir.RoleAssistant, Content: []ir.Block{
					{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: longPlain, Name: "f1", Input: "{}"}},
					{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: longSig, Name: "f2", Input: "{}"}},
				}},
				{Role: ir.RoleUser, Content: []ir.Block{
					{Type: ir.BlockToolResult, ToolResult: &ir.ToolResult{ToolUseID: longPlain, Content: []ir.Block{{Type: ir.BlockText, Text: "r1"}}}},
					{Type: ir.BlockToolResult, ToolResult: &ir.ToolResult{ToolUseID: longSig, Content: []ir.Block{{Type: ir.BlockText, Text: "r2"}}}},
				}},
			},
		}
		lossy := oc.(codec.LossyEncoder)
		body, notes, err := lossy.EncodeRequestLossy(req)
		if err != nil {
			t.Fatal(err)
		}
		plainBody, err := oc.EncodeRequest(req)
		if err != nil || string(plainBody) != string(body) {
			t.Fatalf("EncodeRequest 与 Lossy 不一致: %v", err)
		}
		var w struct {
			Input []struct {
				Type   string `json:"type"`
				CallID string `json:"call_id"`
			} `json:"input"`
		}
		if err := json.Unmarshal(body, &w); err != nil {
			t.Fatal(err)
		}
		var calls, outs []string
		for _, it := range w.Input {
			switch it.Type {
			case "function_call":
				calls = append(calls, it.CallID)
			case "function_call_output":
				outs = append(outs, it.CallID)
			}
		}
		if len(calls) != 2 || len(outs) != 2 {
			t.Fatalf("条目数不对: calls=%v outs=%v body=%s", calls, outs, body)
		}
		for i := 0; i < 2; i++ {
			if len(calls[i]) > 64 || calls[i] != outs[i] {
				t.Fatalf("第 %d 对 call_id 超长或失配: %q vs %q", i, calls[i], outs[i])
			}
		}
		if calls[1] != "call_"+strings.Repeat("b", 50) {
			t.Fatalf("thought 签名后缀应剥净保留原前缀, got %q", calls[1])
		}
		if !notesContainPrefix(notes, "rewrote tool call id") {
			t.Fatalf("超长 call_id 收敛应报改写注记: %v", notes)
		}
		if req.Messages[0].Content[0].ToolUse.ID != longPlain {
			t.Fatal("原请求不应被改写")
		}
	})

	t.Run("出站非fc或ctc前缀ItemID省略且流式与非流式响应不合成错前缀", func(t *testing.T) {
		req := &ir.Request{
			Model: "m",
			Messages: []ir.Message{{Role: ir.RoleAssistant, Content: []ir.Block{
				{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "call_ok1", ItemID: "tooluse_bad1", Name: "f1", Input: "{}"}},
				{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "call_ok2", ItemID: "fc_good", Name: "f2", Input: "{}"}},
				{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "call_ok3", ItemID: "msg_bad", Kind: ir.ToolCustom, Name: "patch", InputText: "x", Input: `{"input":"x"}`}},
			}}},
		}
		lossy := oc.(codec.LossyEncoder)
		body, notes, err := lossy.EncodeRequestLossy(req)
		if err != nil {
			t.Fatal(err)
		}
		var w struct {
			Input []struct {
				Type string `json:"type"`
				ID   string `json:"id"`
			} `json:"input"`
		}
		if err := json.Unmarshal(body, &w); err != nil {
			t.Fatal(err)
		}
		var gotIDs []string
		for _, it := range w.Input {
			if it.Type == "function_call" || it.Type == "custom_tool_call" {
				gotIDs = append(gotIDs, it.ID)
			}
		}
		if strings.Join(gotIDs, ",") != ",fc_good," {
			t.Fatalf("ItemID 前缀过滤不对: %v\n%s", gotIDs, body)
		}
		if !notesContainPrefix(notes, "rewrote tool item id") {
			t.Fatalf("缺 item id 改写注记: %v", notes)
		}

		// 出站响应方向：custom 合成 ctc_ 前缀，普通合成 fc_ 前缀。
		resp := &ir.Response{
			ID: "resp_1",
			Content: []ir.Block{
				{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "call_ok3", Kind: ir.ToolCustom, Name: "patch", InputText: "x"}},
				{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "call_ok1", Name: "f1", Input: "{}"}},
			},
			StopReason: ir.StopEndTurn,
		}
		encResp, err := ic.EncodeResponse(resp)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(encResp), `"id":"ctc_`) || !strings.Contains(string(encResp), `"id":"fc_`) {
			t.Fatalf("响应合成条目 id 前缀不对: %s", encResp)
		}
	})
}

func notesContainPrefix(notes []string, prefix string) bool {
	for _, n := range notes {
		if strings.HasPrefix(n, prefix) {
			return true
		}
	}
	return false
}
