package responses

import (
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// citation.go 承载 output_text.annotations 与 IR Citation 之间的双向映射。
//
// 本协议的标注字段是平的（chat 形态嵌一层 url_citation 子对象），且没有
// cited_text 字段——只有 URL、标题与偏移量。允许无范围标注：定位不了
// 范围时偏移量留零值照发，客户端拿 URL 仍能渲染来源。

// orEmptyAnnotation 把 nil 指针换成零值，让调用方少写一层判空。
// annotation.added 帧的 annotation 键可以缺失（畸形上游），缺失时解出 nil。
func orEmptyAnnotation(a *annotation) *annotation {
	if a == nil {
		return &annotation{}
	}
	return a
}

// decodeAnnotations 线上标注 -> IR，并回报跳过的「非 url_citation」标注条数。
//
// 按 type 过滤：本协议的标注类型可能扩展（file_citation / container_file_citation /
// file_path 等），认不出的跳过而不是照 url 位解——别的类型的来源身份是文件/容器
// 下标而非 URL，混进来会指向错误来源。IR.Citation 以 URL 为身份，装不下这些形态，
// 故跳过条数经第二返回值 droppedNonURL 报出，由调用方计入有损注记：解码侧此前对
// 这类标注静默丢弃，客户端连「有个来源没了」都看不到。
//
// 空 type 放行（部分兼容端省略）。空 URL 的 url_citation 连自己协议里都无从渲染，
// 收下只会往下游传一条空壳，同样跳过——但不计入 droppedNonURL：那是「形态装得下
// 但字段为空」的空壳，与「另一种引用形态无处落脚」分账，措辞不同不可混计。
func decodeAnnotations(as []annotation) (cites []ir.Citation, droppedNonURL int) {
	if len(as) == 0 {
		return nil, 0
	}
	out := make([]ir.Citation, 0, len(as))
	for _, a := range as {
		if a.Type != "" && a.Type != "url_citation" {
			droppedNonURL++
			continue
		}
		if a.URL == "" {
			continue
		}
		out = append(out, ir.Citation{
			URL:   a.URL,
			Title: a.Title,
			Start: a.StartIndex,
			End:   a.EndIndex,
		})
	}
	return ir.DedupeCitations(out), droppedNonURL
}

// encodeAnnotations IR -> 线上标注。无法解析范围的条目保留（零偏移量），
// 判据与取舍见 citation.go 头注。
// 没有 URL 的引用跳过：url_citation 以 URL 为来源身份，空 url 的标注会让
// 客户端渲染出一个跳不动的引用。丢弃条数由调用方计入损耗注记。
func encodeAnnotations(text string, cs []ir.Citation) []annotation {
	if len(cs) == 0 {
		return nil
	}
	out := make([]annotation, 0, len(cs))
	for _, c := range cs {
		if !c.Portable() {
			continue
		}
		a := annotation{Type: "url_citation", URL: c.URL, Title: c.Title}
		if start, end, ok := ir.ResolveRange(text, c); ok {
			a.StartIndex = start
			a.EndIndex = end
		}
		out = append(out, a)
	}
	return out
}

// countUnrecoverableCitedText 数出投影到本协议 url_citation 后「被引原文
// cited_text 真正丢失」的引用条数：可移植（带 URL）、自带 cited_text，但该
// 片段无法在输出正文里唯一定位——偏移量只能留零值，客户端无从按范围切片还原
// 被引原文。能在正文里唯一定位的不计：客户端按 start/end 切片即可还原，不算
// 丢失（计了就是假阳性）。没有 URL 的文档类引用整条装不下，已由
// CountResponseNonPortableCitations / CitationDropNote 分账，这里跳过不重复计。
// 判据与 encodeAnnotations 的 ResolveRange 分支逐字同源：编码时定位不到的，
// 正是这里计为丢失的，诊断与实际编码不漂移。
func countUnrecoverableCitedText(text string, cs []ir.Citation) int {
	n := 0
	for _, c := range cs {
		if !c.Portable() || c.CitedText == "" {
			continue
		}
		if _, _, ok := ir.ResolveRange(text, c); !ok {
			n++
		}
	}
	return n
}

// countResponseUnrecoverableCitedText 扫非流式响应全部文本块，汇总不可还原的
// 被引原文条数。与流式编码器共用 countUnrecoverableCitedText 判据（规则 b）。
func countResponseUnrecoverableCitedText(resp *ir.Response) int {
	if resp == nil {
		return 0
	}
	n := 0
	for _, b := range resp.Content {
		n += countUnrecoverableCitedText(b.Text, b.Citations)
	}
	return n
}
