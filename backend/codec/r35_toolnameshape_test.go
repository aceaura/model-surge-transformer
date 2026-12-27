package codec_test

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR35ToolNameCharsetShaping(t *testing.T) {
	longDotName := strings.Repeat("ns.", 30) + "tail" // 95 bytes, 全合法字符替换后仍超 64
	origNames := []string{"weather.get", "weather:get", "weather_get", longDotName, "already_ok-1"}

	for _, proto := range []string{codec.ProtocolAnthropic, codec.ProtocolChatCompletions, codec.ProtocolResponses} {
		t.Run(proto, func(t *testing.T) {
			req := &ir.Request{
				Model: "m", MaxTokens: 512,
				Tools: []ir.Tool{
					{Name: origNames[0], Schema: `{"type":"object"}`},
					{Name: origNames[1], Schema: `{"type":"object"}`},
					{Name: origNames[2], Schema: `{"type":"object"}`},
					{Name: longDotName, Schema: `{"type":"object"}`},
					{Name: origNames[4], Schema: `{"type":"object"}`},
				},
				ToolChoice: &ir.ToolChoice{
					Mode:         ir.ToolChoiceTool,
					Name:         origNames[0],
					AllowedTools: []string{origNames[0], origNames[1], origNames[0]},
				},
				Messages: []ir.Message{
					{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "look up weather"}}},
					{Role: ir.RoleAssistant, Content: []ir.Block{
						{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "t1", Name: origNames[0], Input: "{}"}},
						{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "t2", Name: origNames[1], Input: "{}"}},
					}},
					{Role: ir.RoleUser, Content: []ir.Block{
						{Type: ir.BlockToolResult, ToolResult: &ir.ToolResult{ToolUseID: "t1", Content: []ir.Block{{Type: ir.BlockText, Text: "sunny"}}}},
						{Type: ir.BlockToolResult, ToolResult: &ir.ToolResult{ToolUseID: "t2", Content: []ir.Block{{Type: ir.BlockText, Text: "windy"}}}},
					}},
				},
			}
			// 额外放一个同族 Raw 指名选择器变体，验证 Raw.name 同步。
			rawReq := req.Clone()
			rawReq.ToolChoice = &ir.ToolChoice{
				Mode: ir.ToolChoiceTool, Name: origNames[0], RawFamily: proto,
				Raw: json.RawMessage(`{"type":"function","name":"weather.get"}`),
			}
			if proto == codec.ProtocolAnthropic {
				rawReq.ToolChoice.Raw = json.RawMessage(`{"type":"tool","name":"weather.get"}`)
			}
			shapedRaw := rawReq.Clone()
			codec.ShapeRequest(shapedRaw, proto, capsOf(t, proto))
			if shapedRaw.ToolChoice == nil || shapedRaw.ToolChoice.Mode != ir.ToolChoiceTool {
				t.Fatalf("Raw 指名选择器被误降级: %+v", shapedRaw.ToolChoice)
			}

			shaped := req.Clone()
			shapeNotes := codec.ShapeRequest(shaped, proto, capsOf(t, proto))
			re := regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
			gotNames := make([]string, len(shaped.Tools))
			used := map[string]bool{}
			for i, tl := range shaped.Tools {
				if !re.MatchString(tl.Name) {
					t.Fatalf("工具名 %q 不合 ^[a-zA-Z0-9_-]{1,64}$", tl.Name)
				}
				if used[tl.Name] {
					t.Fatalf("清洗后工具名撞车: %q", tl.Name)
				}
				used[tl.Name] = true
				gotNames[i] = tl.Name
			}
			// 原本合法的 weather_get 与 already_ok-1 绝不被抢名。
			if gotNames[2] != "weather_get" || gotNames[4] != "already_ok-1" {
				t.Fatalf("合法原名被改动: %v", gotNames)
			}
			if gotNames[0] == gotNames[1] || gotNames[0] == "weather_get" {
				t.Fatalf("weather.get 与 weather:get 未正确去重: %v", gotNames)
			}
			if shaped.ToolChoice == nil || shaped.ToolChoice.Mode != ir.ToolChoiceTool || shaped.ToolChoice.Name != gotNames[0] {
				t.Fatalf("tool_choice 未同步或降级: %+v, want name=%q", shaped.ToolChoice, gotNames[0])
			}
			// AllowedTools 中 weather.get 改到 gotNames[0]，weather:get 改到 gotNames[1]，去重后共 2 个。
			if len(shaped.ToolChoice.AllowedTools) != 2 ||
				shaped.ToolChoice.AllowedTools[0] != gotNames[0] ||
				shaped.ToolChoice.AllowedTools[1] != gotNames[1] {
				t.Fatalf("AllowedTools 未同步去重: %v", shaped.ToolChoice.AllowedTools)
			}
			if u0 := shaped.Messages[1].Content[0].ToolUse.Name; u0 != gotNames[0] {
				t.Errorf("历史 tool_use[0] 名字 = %q, want %q", u0, gotNames[0])
			}
			if u1 := shaped.Messages[1].Content[1].ToolUse.Name; u1 != gotNames[1] {
				t.Errorf("历史 tool_use[1] 名字 = %q, want %q", u1, gotNames[1])
			}
			// 经出站编码后 tool_choice 不降级、wire 工具名全合规。
			oc, _ := codec.Outbound(proto)
			body, encNotes, err := oc.(codec.LossyEncoder).EncodeRequestLossy(req)
			if err != nil {
				t.Fatal(err)
			}
			for _, n := range encNotes {
				if strings.Contains(n, "downgraded to auto") {
					t.Errorf("tool_choice 不应降级: %s", n)
				}
			}
			for _, n := range shapeNotes {
				if strings.HasPrefix(n, "dropped") || strings.HasPrefix(n, "replaced") {
					t.Errorf("改名属无损同步，不应报有损注记: %s", n)
				}
			}
			if !hasNoteWith(shapeNotes, "rewrote tool name") {
				t.Errorf("缺少 rewrote tool name 注记: %v", shapeNotes)
			}
			// 调用方原请求未被原地改写。
			if req.Tools[0].Name != "weather.get" || req.Messages[1].Content[0].ToolUse.Name != "weather.get" {
				t.Errorf("原请求被改了: %q", req.Tools[0].Name)
			}
			_ = body
		})
	}

	// Gemini 允许点号工具名，不触发白名单收敛。
	gemReq := &ir.Request{Model: "gemini-2.5-pro", Tools: []ir.Tool{{Name: "weather.get", Schema: `{"type":"object"}`}}}
	ocGem, _ := codec.Outbound("gemini")
	gb, err := ocGem.EncodeRequest(gemReq)
	if err != nil || !strings.Contains(string(gb), "weather.get") {
		t.Errorf("Gemini 工具名 weather.get 不应被改写: err=%v body=%s", err, gb)
	}
}
