package codec_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
)

// TestResponsesRawToolChoiceSurvival 覆盖 R6-R3：
// web_search 被丢但函数工具 f 保留时，同族回写 {"type":"web_search"} 会 400，
// 必须丢弃 tool_choice 并给 loss 注记；存活的 function 选择器原样保留。
func TestResponsesRawToolChoiceSurvival(t *testing.T) {
	respIn, _ := codec.Inbound(codec.ProtocolResponses)
	respOut, _ := codec.Outbound(codec.ProtocolResponses)
	lossy := respOut.(codec.LossyEncoder)

	// 1: web_search typed choice + 仅剩函数 f -> 出站无 tool_choice，tools 只有 f，notes 含 tool_choice loss
	req1, err := respIn.DecodeRequest([]byte(
		`{"model":"gpt-x","input":"hi","tools":[{"type":"web_search"},{"type":"function","name":"f","description":"d","parameters":{"type":"object","properties":{}}}],"tool_choice":{"type":"web_search"}}`))
	if err != nil {
		t.Fatalf("decode1: %v", err)
	}
	b1, notes1, err := lossy.EncodeRequestLossy(req1)
	if err != nil {
		t.Fatalf("encode1: %v", err)
	}
	s1 := string(b1)
	if strings.Contains(s1, `"tool_choice"`) {
		t.Errorf("死引用 web_search tool_choice 未清除: %s", s1)
	}
	if !strings.Contains(s1, `"name":"f"`) {
		t.Errorf("函数工具 f 应保留: %s", s1)
	}
	foundLoss := false
	for _, n := range notes1 {
		if strings.Contains(n, "tool_choice") && (strings.HasPrefix(n, "replaced ") || strings.HasPrefix(n, "dropped ")) {
			foundLoss = true
		}
	}
	if !foundLoss {
		t.Errorf("未报 tool_choice 丢失注记: %v", notes1)
	}

	// 2: 正对照 存活 function typed choice 同族原样保留
	req2, err := respIn.DecodeRequest([]byte(
		`{"model":"gpt-x","input":"hi","tools":[{"type":"function","name":"f","parameters":{"type":"object","properties":{}}}],"tool_choice":{"type":"function","name":"f"}}`))
	if err != nil {
		t.Fatalf("decode2: %v", err)
	}
	b2, _, err := lossy.EncodeRequestLossy(req2)
	if err != nil {
		t.Fatalf("encode2: %v", err)
	}
	if !strings.Contains(string(b2), `"tool_choice":{"type":"function","name":"f"}`) {
		t.Errorf("存活 function choice 未原样保留: %s", string(b2))
	}

	// 3: 具名 ghost 指向未声明函数 -> 绝不输出 name:"ghost"（既有降级策略，不回归）
	req3, err := respIn.DecodeRequest([]byte(
		`{"model":"gpt-x","input":"hi","tools":[{"type":"function","name":"f","parameters":{"type":"object","properties":{}}}],"tool_choice":{"type":"function","name":"ghost"}}`))
	if err != nil {
		t.Fatalf("decode3: %v", err)
	}
	b3, _, err := lossy.EncodeRequestLossy(req3)
	if err != nil {
		t.Fatalf("encode3: %v", err)
	}
	if strings.Contains(string(b3), `"ghost"`) {
		t.Errorf("幽灵函数名泄漏到出站: %s", string(b3))
	}

	// 4: mcp typed choice 无 MCP 工具声明 -> 同族也不得回写幽灵 MCP 选择器
	req4, err := respIn.DecodeRequest([]byte(
		`{"model":"gpt-x","input":"hi","tools":[{"type":"function","name":"f","parameters":{"type":"object","properties":{}}}],"tool_choice":{"type":"mcp","server_label":"deepwiki"}}`))
	if err != nil {
		t.Fatalf("decode4: %v", err)
	}
	b4, _, err := lossy.EncodeRequestLossy(req4)
	if err != nil {
		t.Fatalf("encode4: %v", err)
	}
	if strings.Contains(string(b4), `"tool_choice"`) {
		t.Errorf("MCP 工具未声明却回写了 mcp tool_choice: %s", string(b4))
	}
}
