package chatcompletions

import (
	"unicode/utf8"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// citation.go 承载 message.annotations 与 IR Citation 之间的双向映射。
//
// 本协议的标注挂在消息上而非文本块上，偏移量相对于整条消息 content 的
// 拼接文本。IR 的引用挂在块上，因此：
//   - 解码方向要把消息级标注落到某一个文本块上（attachCitations）；
//   - 编码方向要把各块内的偏移量平移回拼接文本坐标系（shiftCitations）。

// attachCitations 把消息级标注按拼接文本范围落回所在文本块，返回挂不上的引用数。
//
// 带范围且能被某文本块完整容纳的标注换算成该块局部坐标（编码侧 shiftCitations
// 会再加回前缀还原拼接坐标）；无范围或跨块/越界的标注维持原行为挂到最后一个
// 文本块——本协议的标注随正文增量在消息尾部到达，无范围时描述的更可能是最近那段。
// 没有任何文本块时整批丢弃：标注没有正文可依附，留着会让下游
// 在一个不存在的块上找偏移量。这一丢弃不能静默——gemini 解码侧对
// 「候选带了引用却没产出文本块」经 codec.DroppedCitationsNote 报出，本协议
// 同损同报（规则 c），故把丢弃数回传给调用方计入响应侧注记。
func attachCitations(blocks []ir.Block, cs []ir.Citation) ([]ir.Block, int) {
	if len(cs) == 0 {
		return blocks, 0
	}
	lastText := -1
	var starts, lens []int
	total := 0
	for i, b := range blocks {
		if b.Type == ir.BlockText {
			lastText = i
			n := utf8.RuneCountInString(b.Text)
			starts = append(starts, total)
			lens = append(lens, n)
			total += n
		}
	}
	if lastText < 0 {
		return blocks, len(cs)
	}
	var toLast []ir.Citation
	for _, c := range cs {
		if c.HasRange() {
			placed := false
			idx := 0
			for i, b := range blocks {
				if b.Type != ir.BlockText {
					continue
				}
				off, n := starts[idx], lens[idx]
				idx++
				if c.Start >= off && c.End <= off+n {
					lc := c
					lc.Start = c.Start - off
					lc.End = c.End - off
					blocks[i].Citations = ir.DedupeCitations(append(blocks[i].Citations, lc))
					placed = true
					break
				}
			}
			if placed {
				continue
			}
		}
		toLast = append(toLast, c)
	}
	if len(toLast) > 0 {
		blocks[lastText].Citations = ir.DedupeCitations(append(blocks[lastText].Citations, toLast...))
	}
	return blocks, 0
}

// shiftCitations 把块内坐标的引用平移到消息拼接文本坐标系。
// prefix 是该块之前所有文本块拼起来的长度（rune 数），own 是本块正文。
//
// 先在自己的块里解析范围再平移：块内定位是精确的（cited_text 就出自
// 这段正文），直接在拼接文本里搜可能命中别块的相同片段。
// 解析不出来时保留原范围（多为跨协议带来的、已是拼接坐标的值）。
func shiftCitations(cs []ir.Citation, prefix, own string) []ir.Citation {
	if len(cs) == 0 {
		return nil
	}
	off := utf8.RuneCountInString(prefix)
	out := make([]ir.Citation, 0, len(cs))
	for _, c := range cs {
		shifted := c
		if start, end, ok := ir.ResolveRange(own, c); ok {
			shifted.Start = start + off
			shifted.End = end + off
		}
		if shifted.CitedText == "" {
			shifted.CitedText = ir.ResolveCitedText(own, c)
		}
		out = append(out, shifted)
	}
	return out
}

// decodeAnnotations 线上标注 -> IR。
//
// 只认 url_citation 形态：判别看子对象而不是 type 字符串，因为部分兼容端
// 省略 type 却给了 url_citation。file_citation 等其他类型没有这个子对象，
// 自然被跳过。Chat 的标注以 URL 为来源身份，没有 URL 的那条连自己协议里
// 都无从渲染，收下只会往下游传一条空壳。
func decodeAnnotations(as []annotation) []ir.Citation {
	if len(as) == 0 {
		return nil
	}
	out := make([]ir.Citation, 0, len(as))
	for _, a := range as {
		uc := a.URLCitation
		if uc == nil || uc.URL == "" {
			continue
		}
		out = append(out, ir.Citation{
			URL:       uc.URL,
			Title:     uc.Title,
			CitedText: uc.CitedText,
			Start:     uc.StartIndex,
			End:       uc.EndIndex,
		})
	}
	return ir.DedupeCitations(out)
}

// encodeAnnotations IR -> 线上标注。
//
// 与 Anthropic 不同，本协议允许无范围标注（start/end 为零值照发）：
// 客户端拿 URL 与 cited_text 就能渲染来源，偏移量只影响高亮。
// 所以定位不了范围时不丢条目，只在能解析时补出偏移量。
// 没有 URL 的引用跳过：url_citation 以 URL 为来源身份，写一条空 url 的标注
// 会让客户端渲染出一个跳不动的引用。丢弃条数由调用方计入损耗注记。
func encodeAnnotations(text string, cs []ir.Citation) []annotation {
	if len(cs) == 0 {
		return nil
	}
	out := make([]annotation, 0, len(cs))
	for _, c := range cs {
		if !c.Portable() {
			continue
		}
		uc := &urlCitation{
			URL:       c.URL,
			Title:     c.Title,
			CitedText: ir.ResolveCitedText(text, c),
		}
		if start, end, ok := ir.ResolveRange(text, c); ok {
			uc.StartIndex = start
			uc.EndIndex = end
		}
		out = append(out, annotation{Type: "url_citation", URLCitation: uc})
	}
	return out
}
