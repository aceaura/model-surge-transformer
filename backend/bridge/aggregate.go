package bridge

import (
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// Aggregate 非流式聚合：消费与流式路径相同的 IR Event 序列。
// 零值可用；闸门撞限经 Overflow 查询，异常终止经 IncompleteTools 与
// 响应完成态表达，调用方不得只看 error == nil 当正常响应。
type Aggregate struct {
	agg ir.Aggregator
}

// Add 累积一个事件。
func (a *Aggregate) Add(ev ir.Event) { a.agg.Add(ev) }

// AddAll 累积一批事件。
func (a *Aggregate) AddAll(evs []ir.Event) {
	for _, ev := range evs {
		a.agg.Add(ev)
	}
}

// Overflow 非空表示撞了累积闸门（响应体/块数上限），内容为闸门说明。
func (a *Aggregate) Overflow() string { return a.agg.Overflow() }

// IncompleteTools 返回入参发到一半断流的工具调用 ID/名称线索。
func (a *Aggregate) IncompleteTools() []string { return a.agg.IncompleteTools() }

// Response 物化聚合结果。异常终止时响应带完成状态与残片证据，
// 不伪装正常 completed。
func (a *Aggregate) Response() *ir.Response { return a.agg.Response() }