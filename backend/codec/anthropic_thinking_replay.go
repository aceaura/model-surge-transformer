package codec

import (
	"strconv"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// Anthropic 的 enabled（非 adaptive）扩展思考要求：历史里的 assistant tool_use
// 回合必须带回其 thinking/redacted_thinking 块，否则上游 400
// "Expected thinking or redacted_thinking, but found tool_use"
//（LiteLLM #14194 / #9020）。
// 反向约束同样真实：只要还有任何一条 assistant 消息带着会真正发出去的
// thinking/redacted_thinking 块，就不能关掉 thinking——否则 Anthropic 会报
// "When thinking is disabled, an assistant message cannot contain thinking"
//（LiteLLM #18926）。两个条件同时满足时，关掉本轮 thinking（省略 thinking 字段，
// 连 output_config.effort 一并由 Thinking=nil 自然撤下）比整轮 400 好。

// AnthropicThinkingNeedsReplayedBlocks 判定 thinking 形态是否为要求回放思考块的
// enabled（预算型）思考：adaptive / disabled / 未开启都不要求。
func AnthropicThinkingNeedsReplayedBlocks(t *ir.ThinkingConfig) bool {
	return t != nil && t.On() && !t.Adaptive
}

// anthropicEmitsThinkingBlock 与 anthropic encodeBlock 的 BlockThinking 分支同口径：
// 判断该块在 Anthropic 出站线上是否真的会留下 thinking / redacted_thinking。
// 空壳（正文与可用签名皆空、redacted 无密文）会被编码器跳过，线上没有它，
// 不能拿它当作「历史里还有思考块所以禁关 thinking」的依据。
func anthropicEmitsThinkingBlock(b ir.Block) bool {
	if b.Type != ir.BlockThinking || b.Thinking == nil {
		return false
	}
	if b.Thinking.Redacted {
		return b.Thinking.RedactedData != ""
	}
	sig := ""
	if !ForeignSignature(b.Thinking, ProtocolAnthropic) {
		sig = b.Thinking.Signature
	}
	return b.Thinking.Text != "" || sig != ""
}

// stripAnthropicThinkingForDisabled 在明确 thinking.type=disabled 时剥掉 assistant
// 历史里的 thinking/redacted_thinking 块：上游 Anthropic 对 disabled 请求中任何带
// thinking 块的 assistant 消息都会 400（"When thinking is disabled, an assistant
// message ... cannot contain thinking"，LiteLLM #18926/#18929），即使该消息不在末尾。
// 非思考块顺序原样保留；剥空的消息补一个文本占位，避免空 content 再次触发 400。
// 注意模型能力改写（shapeAnthropicThinkingModelCaps）已先行把恒开思考模型上的
// disabled 清成 Enabled=nil，这里不会误删那些模型仍然开启的思考块。
func stripAnthropicThinkingForDisabled(req *ir.Request, c *noteCollector) {
	removed := 0
	for i := range req.Messages {
		m := &req.Messages[i]
		if m.Role != ir.RoleAssistant {
			continue
		}
		var out []ir.Block
		removedHere := false
		for _, b := range m.Content {
			if b.Type == ir.BlockThinking {
				removed++
				removedHere = true
				continue
			}
			out = append(out, b)
		}
		if removedHere {
			if len(out) == 0 {
				out = append(out, ir.Block{Type: ir.BlockText, Text: ConversationPlaceholder})
			}
			m.Content = out
		}
	}
	if removed > 0 {
		c.drop("thinking blocks",
			"thinking.type=disabled is set and Anthropic rejects assistant thinking/redacted_thinking blocks when thinking is disabled ('When thinking is disabled, an assistant message cannot contain thinking'); removed "+strconv.Itoa(removed)+" historical thinking block(s)")
	}
}

func shapeAnthropicThinkingReplay(req *ir.Request, c *noteCollector) {
	if req.Thinking != nil && req.Thinking.Off() {
		stripAnthropicThinkingForDisabled(req, c)
	}
	if !AnthropicThinkingNeedsReplayedBlocks(req.Thinking) {
		return
	}
	hasToolUse := false
	anyThinkingOnWire := false
	for _, m := range req.Messages {
		if m.Role != ir.RoleAssistant {
			continue
		}
		for _, b := range m.Content {
			if b.Type == ir.BlockToolUse {
				hasToolUse = true
			}
			if anthropicEmitsThinkingBlock(b) {
				anyThinkingOnWire = true
			}
		}
	}
	// anyThinkingOnWire 为真时已涵盖「最后一条 tool_use 助手消息带思考块」，
	// 因此只要全史助手消息里没有任何会上线的思考块，这条 tool_use 必缺思考块。
	if !hasToolUse || anyThinkingOnWire {
		return
	}
	req.Thinking = nil
	c.drop("thinking",
		"assistant tool_use in history has no replayed thinking blocks and no other assistant turn carries thinking: Anthropic rejects enabled thinking here ('Expected thinking or redacted_thinking, but found tool_use')")
}

// shapeAnthropicThinkingFirst 把 assistant 回合里会上线的思考块归位到 text/tool_use 之前。
// Anthropic 官方要求思考块排在 content 最前（thinking blocks come first in content,
// ahead of text and tool_use blocks），否则开启 thinking 时首块为 tool_use 触发 400。
// 只重排 thinking 与非思考块的分组，思考块彼此之间、非思考块彼此之间的相对顺序均不变，
// 不修改 Thinking 属性、不改动 thinking 参数（与 shapeAnthropicThinkingReplay 分工）。
func shapeAnthropicThinkingFirst(req *ir.Request) {
	for i := range req.Messages {
		m := &req.Messages[i]
		if m.Role != ir.RoleAssistant || len(m.Content) < 2 {
			continue
		}
		seenNonThink, misplaced := false, false
		for _, b := range m.Content {
			if anthropicEmitsThinkingBlock(b) {
				if seenNonThink {
					misplaced = true
				}
			} else {
				seenNonThink = true
			}
		}
		if !misplaced {
			continue
		}
		joined := make([]ir.Block, 0, len(m.Content))
		for _, b := range m.Content {
			if anthropicEmitsThinkingBlock(b) {
				joined = append(joined, b)
			}
		}
		for _, b := range m.Content {
			if !anthropicEmitsThinkingBlock(b) {
				joined = append(joined, b)
			}
		}
		m.Content = joined
	}
}
