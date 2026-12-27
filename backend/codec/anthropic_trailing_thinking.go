package codec

import "github.com/aceaura/model-surge-transformer/backend/ir"

// shapeAnthropicTrailingThinking 处理「整条请求最后一个块是 thinking」的截断重试
// 场景：Anthropic 上游报 400 `The final block in an assistant message cannot be
// thinking.`（官方 thinking-troubleshooting 给出两种修法：删截断消息，或在其后
// 补一条 user 消息）。
//
// 采用「补 user 续话消息」而非删块：原 assistant 的 thinking 正文、signature 与
// redacted_thinking 密文逐字保留，不触发思考块被修改的校验（R63 亦锁定 signature
// 键保留）。补位不丢失客户端任何约束，按结构性兜底惯例不报有损说明（crossmatrix
// 锁定同族 thinking/redacted/signature 探针零注记）。
func shapeAnthropicTrailingThinking(req *ir.Request) {
	if len(req.Messages) == 0 {
		return
	}
	lastMsg := &req.Messages[len(req.Messages)-1]
	if lastMsg.Role != ir.RoleAssistant || len(lastMsg.Content) == 0 {
		return
	}
	last := lastMsg.Content[len(lastMsg.Content)-1]
	if last.Type != ir.BlockThinking || !anthropicEmitsThinkingBlock(last) {
		return
	}
	req.Messages = append(req.Messages, ir.Message{
		Role:    ir.RoleUser,
		Content: []ir.Block{{Type: ir.BlockText, Text: ConversationPlaceholder}},
	})
}
