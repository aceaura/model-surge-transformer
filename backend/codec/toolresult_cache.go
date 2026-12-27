package codec

import (
	"fmt"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// Anthropic 拒绝嵌在 tool_result.content 子块上的 cache_control（上游原文：
// "cache_control may not be specified within `tool_result.content`. Instead,
// place it directly on `tool_result`"）。一个 tool_result 只收一个外层断点。
// 这里按 Bifrost 同款做法把最后一个嵌套断点上提（它的位置最靠后、覆盖前缀最长），
// 编码器与 ShapeRequest 共用同一纯函数，保证直编与有损编码产出一致。

// ToolResultOuterCache 计算 tool_result 块应落的外层 cache_control：
// 默认取块自身的 CacheCtl/CacheTTL，若子块里还有断点则由最后一个非空断点覆盖。
func ToolResultOuterCache(b ir.Block) (ctl, ttl string) {
	ctl, ttl = b.CacheCtl, b.CacheTTL
	if b.ToolResult == nil {
		return ctl, ttl
	}
	for i := range b.ToolResult.Content {
		if c := b.ToolResult.Content[i].CacheCtl; c != "" {
			ctl = c
			ttl = b.ToolResult.Content[i].CacheTTL
		}
	}
	return ctl, ttl
}

// ToolResultContentWithoutCache 返回剥掉 CacheCtl/CacheTTL 后的子块副本，
// 不改动入参底层数组；供编码器写 tool_result.content 使用。
func ToolResultContentWithoutCache(blocks []ir.Block) []ir.Block {
	if blocks == nil {
		return nil
	}
	out := make([]ir.Block, len(blocks))
	copy(out, blocks)
	for i := range out {
		out[i].CacheCtl = ""
		out[i].CacheTTL = ""
	}
	return out
}

// shapeAnthropicToolResultCache 在整形副本上把 tool_result 子块断点收敛到外层，
// 让随后的 budgetCache 按真实的外层断点数计费（每个 tool_result 至多 1 个）。
func shapeAnthropicToolResultCache(req *ir.Request, c *noteCollector) {
	for mi := range req.Messages {
		blocks := req.Messages[mi].Content
		for bi := range blocks {
			b := &blocks[bi]
			if b.Type != ir.BlockToolResult || b.ToolResult == nil {
				continue
			}
			nested := 0
			for j := range b.ToolResult.Content {
				if b.ToolResult.Content[j].CacheCtl != "" {
					nested++
				}
			}
			if nested == 0 {
				continue
			}
			outerBefore := b.CacheCtl
			ctl, ttl := ToolResultOuterCache(*b)
			b.CacheCtl, b.CacheTTL = ctl, ttl
			b.ToolResult.Content = ToolResultContentWithoutCache(b.ToolResult.Content)
			switch {
			case nested > 1:
				c.replaceLoss("tool_result.cache_control",
					fmt.Sprintf("hoisted the last of %d nested cache markers onto tool_result and dropped the earlier ones: Anthropic rejects cache_control inside tool_result.content and allows one breakpoint per tool_result", nested))
			case outerBefore != "" && outerBefore != ctl:
				c.replaceLoss("tool_result.cache_control",
					"replaced the tool_result cache marker with the nested marker: Anthropic rejects cache_control inside tool_result.content")
			default:
				c.rewrite("tool_result.cache_control",
					"moved nested cache_control out of tool_result.content onto the tool_result block, which is where Anthropic accepts it")
			}
		}
	}
}
