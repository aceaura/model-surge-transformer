package bridge

import (
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// ResponseEvents 把完整上游 JSON 响应投影为等价 IR Event 序列，使
// 「上游忽略 stream 返回 JSON」的兜底汇入同一后续路径（设计文档 §8.5）。
func ResponseEvents(resp *ir.Response) []ir.Event { return ir.ResponseEvents(resp) }

// AggregateResponse 直接由完整响应聚合（非流式客户端 + JSON 上游）。
func AggregateResponse(resp *ir.Response) *ir.Response {
	var a Aggregate
	a.AddAll(ResponseEvents(resp))
	return a.Response()
}