package bridge

import (
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// Aggregate 非流式聚合：消费与流式路径相同的 IR Event 序列。
// 零值可用；闸门撞限经 Overflow 查询，异常终止经 IncompleteTools 与
// 响应完成态表达，调用方不得只看 error == nil 当正常响应。
type Aggregate struct {
	agg     ir.Aggregator
	lastErr *ir.Error
}

// Add 累积一个事件；EvError 记入 LastError，不写入响应正文或终止原因。
func (a *Aggregate) Add(ev ir.Event) {
	if ev.Type == ir.EvError && ev.Err != nil {
		errCopy := *ev.Err
		a.lastErr = &errCopy
	}
	a.agg.Add(ev)
}

// LastError 返回聚合过程中见到的最后一个流内错误（无则 nil）。
func (a *Aggregate) LastError() *ir.Error {
	if a.lastErr == nil {
		return nil
	}
	cp := *a.lastErr
	return &cp
}

// AddAll 累积一批事件（与逐个 Add 等价，EvError 同样记入 LastError）。
func (a *Aggregate) AddAll(evs []ir.Event) {
	for _, ev := range evs {
		a.Add(ev)
	}
}

// Overflow 非空表示撞了累积闸门（响应体/块数上限），内容为闸门说明。
func (a *Aggregate) Overflow() string { return a.agg.Overflow() }

// IncompleteTools 返回入参发到一半断流的工具调用 ID/名称线索。
func (a *Aggregate) IncompleteTools() []string { return a.agg.IncompleteTools() }

// Response 物化聚合结果。异常终止时响应带完成状态与残片证据，
// 不伪装正常 completed。
func (a *Aggregate) Response() *ir.Response { return a.agg.Response() }

// UnsafeToClose 返回不能照常收尾的块标签（截断工具入参、未签名思考块）。
func (a *Aggregate) UnsafeToClose() []string { return a.agg.UnsafeToClose() }

// HasOpenBlocks 报告是否有块在流结束时仍未收到闭合帧。
func (a *Aggregate) HasOpenBlocks() bool { return a.agg.HasOpenBlocks() }
