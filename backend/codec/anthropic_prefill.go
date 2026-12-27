package codec

import (
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// anthropicRejectsAssistantPrefill 镜像 Anthropic 官方 prefill 规则：Claude 4.5 及
// 更早模型接受末条 assistant 预填；Claude 4.6 及之后代际（4.6/4.7/4.8/5+）与
// Fable/Mythos（含 Mythos Preview）返回 400：
// "This model does not support assistant message prefill."
// 未识别出 Claude 家族时 fail-open 返回 false。
func anthropicRejectsAssistantPrefill(model string) bool {
	m := strings.ToLower(model)
	if !anthropicFamilyRecognized(m) {
		return false
	}
	if anthropicIsFableFamily(m) {
		return true
	}
	for _, tok := range []string{"4-6", "4.6", "4-7", "4.7", "4-8", "4.8",
		"sonnet-5", "sonnet.5", "opus-5", "opus.5", "haiku-5", "haiku.5"} {
		if strings.Contains(m, tok) {
			return true
		}
	}
	return false
}

// isAnthropicPureTextPrefill 判定消息是否为纯文本 assistant 预填（只含文本块）。
// 含 thinking、document、tool_use 等复合块的末条 assistant 消息不整条删除：
// 上游对它们另有专属校验（如尾部 thinking 由 shapeAnthropicTrailingThinking
// 补 user 处理），整条裁掉会丢文档或工具调用（R89 锁定复合末条保留）。
func isAnthropicPureTextPrefill(m ir.Message) bool {
	if m.Role != ir.RoleAssistant || len(m.Content) == 0 {
		return false
	}
	for _, b := range m.Content {
		if b.Type != ir.BlockText {
			return false
		}
	}
	return true
}

// shapeAnthropicPrefillGate 对拒收 prefill 的模型循环裁掉末尾连续的纯文本
// assistant 预填消息（Bifrost SupportsAssistantPrefill 分支的收窄版）。
//
// 顺序约束：
//   - 在 shapeAnthropicStrictSchemas 之后：strict 已先因 prefill 剥掉
//     output_config.format 并给出含 "assistant prefill" 的注记（R67 锁定）；
//   - 在 shapeAnthropicTrailingThinking 之后：尾部 thinking 已补 user 收尾，
//     不会被本步误裁。
func shapeAnthropicPrefillGate(req *ir.Request, c *noteCollector) {
	if !anthropicRejectsAssistantPrefill(req.Model) || len(req.Messages) == 0 {
		return
	}
	trimmed := len(req.Messages)
	for trimmed > 0 && isAnthropicPureTextPrefill(req.Messages[trimmed-1]) {
		trimmed--
	}
	if trimmed == len(req.Messages) {
		return
	}
	req.Messages = req.Messages[:trimmed]
	if len(req.Messages) == 0 {
		req.Messages = []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{
			{Type: ir.BlockText, Text: ConversationPlaceholder},
		}}}
	}
	c.replaceLoss("messages", "Anthropic model does not support assistant message prefill (must end with a user message); removed trailing assistant prefill messages so the conversation ends with user")
}
