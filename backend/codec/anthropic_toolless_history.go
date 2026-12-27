package codec

import "github.com/aceaura/model-surge-transformer/backend/ir"

// shapeAnthropicToollessHistory 为「历史含 tool_use/tool_result 块、但最终 tools
// 为空」的请求向 Anthropic 注入一个占位函数工具声明（对齐 LiteLLM add_dummy_tool
// 与 issue #5388 上游 400：Requests which include tool_use or tool_result blocks
// must define tools）。
//
// 必须放在 shapeToolChoice 之后：此时 tool_choice 已因 tools 为空清成 nil（auto），
// 注入占位工具不会逼模型调用它。Strict/CacheCtl 均留空，不占 strict 与断点预算。
func shapeAnthropicToollessHistory(req *ir.Request, c *noteCollector) {
	if len(req.Tools) != 0 {
		return
	}
	hasToolBlock := false
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.Type == ir.BlockToolUse || b.Type == ir.BlockToolResult {
				hasToolBlock = true
				break
			}
		}
		if hasToolBlock {
			break
		}
	}
	if !hasToolBlock {
		return
	}
	req.Tools = append(req.Tools, ir.Tool{
		Name:        "dummy_tool",
		Description: "Placeholder tool declaration for historical tool calls",
		Schema:      `{"type":"object","properties":{}}`,
	})
	c.fill("tools", "Anthropic rejects tool_use or tool_result blocks in messages when tools is omitted (400); declared placeholder function tool dummy_tool to satisfy the constraint")
}
