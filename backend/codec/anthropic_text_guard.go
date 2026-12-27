package codec

import (
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// AnthropicDocumentCompanionText 是 document 块旁补入的最小非空白文本。
// 取 "." 而非空串：上游同时拒收空白文本块（见下），占位本身必须非空白；
// 也避开最终 assistant prefill 的尾随空白修剪。
const AnthropicDocumentCompanionText = "."

// AnthropicSanitizeMessageContent 保证一条消息的线上内容满足 Anthropic 的两条
// 文本校验（Bifrost core/providers/anthropic/chat.go 同规）：
//   - 不含空或纯空白文本块（上游 400 "text content blocks must contain
//     non-whitespace text"）；
//   - 含可投递 PDF document 块时至少有一个非空白文本块（上游 400 "A text block
//     must be included when using documents"）；缺文本时在起始的
//     thinking/redacted_thinking 块之后插入最小占位 "."，避免插到思考块前面
//     破坏「思考开启时 assistant 回合必须以思考块开头」的约束。
//
// 若整条消息只有空白文本块，过滤后为空 content 同样会被拒，落回约定的会话
// 占位文本。函数不改入参切片底层数组，且幂等：整形与编码器两侧各调一次也只会
// 产出同一份字节。
func AnthropicSanitizeMessageContent(blocks []ir.Block) (out []ir.Block, droppedWhitespace bool, addedDocText bool) {
	out = make([]ir.Block, 0, len(blocks))
	for _, b := range blocks {
		if b.Type == ir.BlockText && strings.TrimSpace(b.Text) == "" {
			droppedWhitespace = true
			continue
		}
		out = append(out, b)
	}

	hasDoc := false
	hasText := false
	for _, b := range out {
		// 与 anthropic 编码器 anthropicMediaContainer 同口径：只有有载荷且
		// 嗅出 MIME 为 application/pdf 的 document 才会以 document 型上线，
		// 其余媒体会被降级成文本（本身已提供了文本块）。
		if b.Type == ir.BlockDocument && b.Media != nil && b.Media.HasPayload() && SniffMediaType(b.Media) == "application/pdf" {
			hasDoc = true
		}
		if (b.Type == ir.BlockText || b.Type == ir.BlockRefusal) && strings.TrimSpace(b.Text) != "" {
			hasText = true
		}
	}
	if hasDoc && !hasText {
		at := 0
		for at < len(out) && out[at].Type == ir.BlockThinking {
			at++
		}
		withText := make([]ir.Block, 0, len(out)+1)
		withText = append(withText, out[:at]...)
		withText = append(withText, ir.Block{Type: ir.BlockText, Text: AnthropicDocumentCompanionText})
		withText = append(withText, out[at:]...)
		out = withText
		addedDocText = true
	}
	if len(out) == 0 && len(blocks) > 0 {
		out = []ir.Block{{Type: ir.BlockText, Text: ConversationPlaceholder}}
	}
	return out, droppedWhitespace, addedDocText
}

func shapeAnthropicMessageTextGuard(req *ir.Request, c *noteCollector) {
	for i := range req.Messages {
		cleaned, droppedWS, addedDoc := AnthropicSanitizeMessageContent(req.Messages[i].Content)
		if droppedWS {
			c.drop("text blocks", "Anthropic rejects empty or whitespace-only text content blocks ('text content blocks must contain non-whitespace text')")
		}
		// 文档旁的 "." 占位属结构性校验兜底（与空 content 回填占位同理，
		// 不是丢失客户端约束），不产出有损说明——Anthropic 原生支持 document，
		// 有损矩阵锁定该探针零注记。
		if droppedWS || addedDoc {
			req.Messages[i].Content = cleaned
		}
		shapeAnthropicToolResultInnerContent(&req.Messages[i], c)
	}
	shapeAnthropicPrefillTrailingWhitespace(req)
}

// shapeAnthropicPrefillTrailingWhitespace 修剪末条 assistant 预填最后一个文本块的
// 尾随 " \n\r\t"。Anthropic 对 assistant prefill 拒收尾随空白（400 "messages:
// final assistant content cannot end with trailing whitespace"），Bifrost 在
// chat.go 以 strings.TrimRight(text, " \n\r\t") 修剪同一槽位。调用点位于
// shapeAnthropicMessageTextGuard 内、纯空白文本块已被清洗之后，因此修剪结果必非空；
// 不改动末条文本块之后的块、不碰中间轮 assistant 或非 assistant 消息，也不改写调用方切片。
func shapeAnthropicPrefillTrailingWhitespace(req *ir.Request) {
	if len(req.Messages) == 0 {
		return
	}
	m := &req.Messages[len(req.Messages)-1]
	if m.Role != ir.RoleAssistant || len(m.Content) == 0 {
		return
	}
	for j := len(m.Content) - 1; j >= 0; j-- {
		if m.Content[j].Type != ir.BlockText {
			continue
		}
		trimmed := strings.TrimRight(m.Content[j].Text, " \n\r\t")
		if trimmed != m.Content[j].Text && trimmed != "" {
			out := append([]ir.Block(nil), m.Content...)
			out[j].Text = trimmed
			m.Content = out
		}
		return
	}
}

// shapeAnthropicToolResultInnerContent 清洗 tool_result.content 内层块。
// Anthropic 官方 ToolResultBlockParam 内层只收 text/image/document/search_result/
// tool_reference（或纯字符串），拒收 thinking、redacted_thinking、tool_use 等
// 块型（Bifrost responses.go tool_result 内层 switch 同样只放行白名单块型）。
// 非加密 thinking 折成普通文本保住内容；涂抹块、嵌套工具块与纯空白文本丢弃；
// 清洗后若整槽变空则回填会话占位文本。不触碰 BlockOpaque（同族 tool_reference
// 原样回吐，跨族沿用既有报错契约）与媒体块，且幂等：整形与编码各跑一次字节不变。
func shapeAnthropicToolResultInnerContent(m *ir.Message, c *noteCollector) {
	folded, dropped := 0, 0
	for bi := range m.Content {
		b := &m.Content[bi]
		if b.Type != ir.BlockToolResult || b.ToolResult == nil || len(b.ToolResult.Content) == 0 {
			continue
		}
		orig := b.ToolResult.Content
		out := make([]ir.Block, 0, len(orig))
		for _, ib := range orig {
			switch ib.Type {
			case ir.BlockThinking:
				if ib.Thinking != nil && !ib.Thinking.Redacted && strings.TrimSpace(ib.Thinking.Text) != "" {
					out = append(out, ir.Block{
						Type: ir.BlockText, Text: ib.Thinking.Text,
						CacheCtl: ib.CacheCtl, CacheTTL: ib.CacheTTL,
					})
					folded++
				} else {
					dropped++
				}
			case ir.BlockToolUse, ir.BlockServerToolUse, ir.BlockWebSearchToolResult:
				dropped++
			case ir.BlockText:
				if strings.TrimSpace(ib.Text) == "" {
					dropped++
				} else {
					out = append(out, ib)
				}
			default:
				out = append(out, ib)
			}
		}
		if len(out) == 0 {
			out = append(out, ir.Block{Type: ir.BlockText, Text: ConversationPlaceholder})
		}
		b.ToolResult.Content = out
	}
	if folded > 0 {
		c.replaceLoss("tool result thinking blocks", "Anthropic rejects thinking blocks inside tool_result.content; folded non-redacted thinking text into plain text blocks")
	}
	if dropped > 0 {
		c.drop("non-tool-result blocks in tool_result.content", "Anthropic tool_result.content only accepts text, image, document, search_result and tool_reference blocks and non-blank text")
	}
}

// shapeAnthropicUserThinkingGuard 把非 assistant 消息里的 thinking 块降级为普通文本
// （空白块丢弃）：Anthropic 服务端只收 assistant 角色下的 thinking 块，user 角色
// 里出现即 400 "thinking blocks may only be in `assistant` messages"。放在
// shapeAnthropicMessageTextGuard 之前，产出的文本块一并受文本非空白守卫保护。
func shapeAnthropicUserThinkingGuard(req *ir.Request, c *noteCollector) {
	demoted, dropped := 0, 0
	for i := range req.Messages {
		m := &req.Messages[i]
		if m.Role == ir.RoleAssistant {
			continue
		}
		has := false
		for _, b := range m.Content {
			if b.Type == ir.BlockThinking {
				has = true
				break
			}
		}
		if !has {
			continue
		}
		out := make([]ir.Block, 0, len(m.Content))
		for _, b := range m.Content {
			if b.Type != ir.BlockThinking {
				out = append(out, b)
				continue
			}
			if b.Thinking != nil && strings.TrimSpace(b.Thinking.Text) != "" {
				out = append(out, ir.Block{
					Type: ir.BlockText, Text: b.Thinking.Text,
					CacheCtl: b.CacheCtl, CacheTTL: b.CacheTTL,
				})
				demoted++
			} else {
				dropped++
			}
		}
		if len(out) == 0 {
			out = append(out, ir.Block{Type: ir.BlockText, Text: ConversationPlaceholder})
		}
		m.Content = out
	}
	if demoted > 0 {
		c.replaceLoss("thinking blocks", "Anthropic rejects thinking blocks in non-assistant messages; folded thinking text into plain text blocks")
	}
	if dropped > 0 {
		c.drop("thinking blocks", "Anthropic rejects empty thinking blocks in non-assistant messages; omitted blank thinking blocks")
	}
}
