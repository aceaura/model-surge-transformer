package codec

import (
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// SplitToolResultMedia 把工具结果里的媒体块抽出。
//
// 三个协议的工具结果载荷装不下媒体，但坏法各不相同：responses 的
// function_call_output.output 与 gemini 的 functionResponse.response 都是
// 单个字符串，编码器的 joinText 只取文本块，图片被静默碾掉——模型看不到
// 截图却被要求据此答题，答错且无人知道为什么。chat_completions 的 role:tool
// 消息编出的 image_url part 更糟：上游按格式错误拒收整个请求。
//
// 抽出而不是就地转成文本描述：一句「这里原本有一张图」对模型毫无用处，
// 而把媒体挪到紧随其后的一条用户消息里，模型仍能看到它，只是呈现位置
// 从「工具的输出」变成「用户随后给的材料」。这是有损的，调用方要能看见。
//
// 只看顶层块：工具结果里不会再嵌套工具结果（ir.Sanitize 保证），
// 而文本块里的内容与媒体承载力无关。
func SplitToolResultMedia(blocks []ir.Block) (kept, media []ir.Block) {
	hasMedia := false
	for _, b := range blocks {
		if b.Type.IsMedia() {
			hasMedia = true
			break
		}
	}
	if !hasMedia {
		// 原样返回同一个切片：没有媒体时不该产生一次拷贝，
		// 调用方据此也能省掉后续的追加判断。
		return blocks, nil
	}
	kept = make([]ir.Block, 0, len(blocks))
	for _, b := range blocks {
		if b.Type.IsMedia() {
			media = append(media, b)
			continue
		}
		kept = append(kept, b)
	}
	return kept, media
}

// ToolResultMediaMovedNote 是媒体被挪出工具结果的有损说明。
//
// 措辞落在一处：三个编码器各写一份会漂移，而这条说明是调用方判断
// 「模型看到的材料位置与我发的不同」的唯一线索。
func ToolResultMediaMovedNote(name string) string {
	return "rewrote tool_result content (" + name + " cannot express it: " +
		"its tool result payload carries text only, media moved into a following user turn)"
}

// FoldToolResultThinking 把工具结果内层的非加密 thinking 块折成普通文本块，
// 同时去掉空 thinking 与涂抹块（跨族文本槽位既装不下签名也装不下密文）。
//
// 与 moveToolResultMedia 一样集中在整形阶段：三个 ToolResultTextOnly 目标里，
// chat 的 encodeContent 遇到 thinking 会直接报错拒掉整轮，responses/gemini 的
// joinText 又会把 thinking 正文静默漏掉。折叠后与 anthropic_text_guard.go 的
// 同族处置口径一致，模型仍能读到工具附带的推理正文。
//
// 无 thinking 块时原样返回同一 slice 且 changed=false，不做无谓拷贝。
func FoldToolResultThinking(blocks []ir.Block) (out []ir.Block, changed bool) {
	hasThinking := false
	for _, b := range blocks {
		if b.Type == ir.BlockThinking {
			hasThinking = true
			break
		}
	}
	if !hasThinking {
		return blocks, false
	}
	out = make([]ir.Block, 0, len(blocks))
	for _, b := range blocks {
		if b.Type != ir.BlockThinking {
			out = append(out, b)
			continue
		}
		if b.Thinking != nil && !b.Thinking.Redacted && strings.TrimSpace(b.Thinking.Text) != "" {
			out = append(out, ir.Block{
				Type: ir.BlockText, Text: b.Thinking.Text,
				CacheCtl: b.CacheCtl, CacheTTL: b.CacheTTL,
			})
		}
	}
	return out, true
}

// foldToolResultThinking 在 ShapeRequest 内把文本型工具结果目标（chat / responses /
// gemini，caps.ToolResultTextOnly 为真）的 thinking 内层块折成文本。anthropic 不在此列：
// 它的同族清洗已由 shapeAnthropicToolResultInnerContent 负责并保留自身注记口径。
// 只调用一次，重复整形幂等（折出的纯文本块不含 thinking，第二趟不再产生注记）。
func foldToolResultThinking(req *ir.Request, caps Capabilities, c *noteCollector) {
	if !caps.ToolResultTextOnly {
		return
	}
	changed := false
	for i := range req.Messages {
		m := &req.Messages[i]
		for j := range m.Content {
			b := &m.Content[j]
			if b.Type != ir.BlockToolResult || b.ToolResult == nil || len(b.ToolResult.Content) == 0 {
				continue
			}
			folded, did := FoldToolResultThinking(b.ToolResult.Content)
			if did {
				b.ToolResult.Content = folded
				changed = true
			}
		}
	}
	if changed {
		c.replaceLoss("tool result thinking blocks",
			"target tool result carries text only, folded non-redacted thinking text into plain text blocks and omitted redacted or empty thinking blocks")
	}
}
