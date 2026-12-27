package responses

import (
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// Responses 流里 output_index 只是槽序，工具身份是 call_id（及条目 id）。
// 非规范上游会在 output_item.added 之前发 function_call_arguments.delta 或
// function_call_arguments.done：这些帧不带 name，不能即开空名块——先攒进
// pending，等 added 或 output_item.done 补齐身份再开块冲洗。

const (
	noteToolCallIDConflict = "rewrote tool input (discarded trailing argument frame whose tool identity conflicts with the opened or buffered identity for this slot)"
	noteToolPendSuperseded = "rewrote tool input (superseded diverging early buffered arguments with the finalized arguments from the identity frame)"
	noteToolPendDropped    = "dropped buffered tool arguments (early argument frames never got a function_call or custom_tool_call identity before the stream closed)"
)

type pendingCall struct {
	itemID  string
	text    string
	doneVal string
	hasDone bool
}

func pendValue(p *pendingCall) string {
	if p == nil {
		return ""
	}
	if p.hasDone {
		return p.doneVal
	}
	return p.text
}

// callOutputIndex 优先用 item_id 二级索引把增量帧路由到所属条目槽：
// 官方 delta/done 帧必带 item_id（item.done 在 ev.Item.ID 上），少数上游 output_index 会漂或复用。
func (d *streamDecoder) callOutputIndex(ev wireStreamEvent) int {
	id := ev.ItemID
	if id == "" && ev.Item != nil {
		id = ev.Item.ID
	}
	if id != "" {
		if oi, ok := d.itemIDOutput[id]; ok {
			return oi
		}
	}
	return ev.OutputIndex
}

// routeToolDelta 处理 arguments/input 的增量与 part 级 done 帧：
// 块已开则即时下发，块未开则入 pending 缓冲（不报有损注记）。
func (d *streamDecoder) routeToolDelta(ev wireStreamEvent, val string, done, custom bool) []ir.Event {
	out := d.start(ev)
	oi := d.callOutputIndex(ev)
	key := callKey(oi)
	if _, closed := d.closed[key]; closed {
		// 闭块后迟到的增量帧不得再开新块。
		return out
	}
	if idx, open := d.lookup(key); open {
		if openedItem := d.callItemID[key]; openedItem != "" && ev.ItemID != "" && openedItem != ev.ItemID {
			// 开着的块与帧携带的 item_id 身份冲突：弃这条后缀，保已发前缀。
			d.notes = append(d.notes, noteToolCallIDConflict)
			return out
		}
		if done {
			return append(out, d.backfill(key, ir.BlockToolUse, val, ir.EvToolInput)...)
		}
		if val != "" {
			d.accText(idx, val)
			out = append(out, ir.Event{Type: ir.EvToolInput, Index: idx, Text: val})
		}
		return out
	}

	if d.pendingCalls == nil {
		d.pendingCalls = map[string]*pendingCall{}
	}
	pc := d.pendingCalls[key]
	if pc == nil {
		pc = &pendingCall{}
		d.pendingCalls[key] = pc
	}
	if pc.itemID != "" && ev.ItemID != "" && pc.itemID != ev.ItemID {
		// 同一未开槽上出现了另一个 item_id 的续片：属于身份冲突的后缀，丢弃。
		d.notes = append(d.notes, noteToolCallIDConflict)
		return out
	}
	if pc.itemID == "" && ev.ItemID != "" {
		pc.itemID = ev.ItemID
	}
	if ev.ItemID != "" {
		if d.itemIDOutput == nil {
			d.itemIDOutput = map[string]int{}
		}
		d.itemIDOutput[ev.ItemID] = oi
	}
	if done {
		if pc.hasDone && pc.doneVal != val {
			d.notes = append(d.notes, noteToolCallIDConflict)
			return out
		}
		if pc.text != "" {
			if _, ok := missingSuffix(pc.text, val); !ok && val != pc.text {
				// done 与已缓冲增量分叉：保留已缓冲前缀，弃分叉终态后缀。
				d.notes = append(d.notes, noteToolCallIDConflict)
				return out
			}
		}
		pc.doneVal = val
		pc.hasDone = true
	} else if val != "" {
		pc.text += val
	}
	return out
}

// takePending 取出并清除该槽（或同 item_id 映射到邻近槽）的 pending 缓冲。
func (d *streamDecoder) takePending(oi int, itemID string) *pendingCall {
	key := callKey(oi)
	pc := d.pendingCalls[key]
	delete(d.pendingCalls, key)
	if itemID != "" {
		// 二级索引可能把早到 delta 记到了另一个 output_index 下：一并找回合并。
		for otherKey, other := range d.pendingCalls {
			if other != pc && other.itemID != "" && other.itemID == itemID {
				merged := mergePending(pc, other)
				pc = merged
				delete(d.pendingCalls, otherKey)
			}
		}
		d.itemIDOutput[itemID] = oi
	}
	return pc
}

func mergePending(a, b *pendingCall) *pendingCall {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	out := &pendingCall{itemID: a.itemID, text: a.text + b.text}
	if out.itemID == "" {
		out.itemID = b.itemID
	}
	// done 终态是完整值：只要任一份是 b 的 done 或 a 的 done，优先用更完整的那份。
	switch {
	case a.hasDone && b.hasDone:
		if strings.HasPrefix(a.doneVal, b.doneVal) {
			out.doneVal = a.doneVal
		} else {
			out.doneVal = b.doneVal
		}
		out.hasDone = true
	case a.hasDone:
		out.doneVal, out.hasDone = a.doneVal, true
	case b.hasDone:
		out.doneVal, out.hasDone = b.doneVal, true
	}
	return out
}

func (d *streamDecoder) registerToolCall(key string, oi int, item wireRespItem) {
	if d.callRawID == nil {
		d.callRawID = map[string]string{}
	}
	if d.callItemID == nil {
		d.callItemID = map[string]string{}
	}
	if d.itemIDOutput == nil {
		d.itemIDOutput = map[string]int{}
	}
	d.callRawID[key] = item.CallID
	d.callItemID[key] = item.ID
	if item.ID != "" {
		d.itemIDOutput[item.ID] = oi
	}
}

// toolCallConflict 判 done/added 的身份是否与开块时记录的身份冲突。
func (d *streamDecoder) toolCallConflict(key string, item wireRespItem) bool {
	openedRaw := d.callRawID[key]
	if openedRaw != "" && item.CallID != "" && openedRaw != item.CallID {
		return true
	}
	openedItem := d.callItemID[key]
	if openedItem != "" && item.ID != "" && openedItem != item.ID {
		return true
	}
	return false
}

// mergeAddedArgs 把早到缓冲值与 added 帧自带参数合并成开块后该下发的一段值。
func (d *streamDecoder) mergeAddedArgs(pend *pendingCall, addedArgs string) string {
	base := pendValue(pend)
	if addedArgs == "" {
		return base
	}
	if base == "" || strings.HasPrefix(addedArgs, base) {
		return addedArgs
	}
	if strings.HasPrefix(base, addedArgs) {
		return base
	}
	// added 自带的参数与早到增量分叉：added 携带正式身份与初值，采用它并报改写。
	d.notes = append(d.notes, noteToolPendSuperseded)
	return addedArgs
}

func (d *streamDecoder) newToolUseBlock(item wireRespItem, custom bool) ir.Block {
	tid := resolveToolCallID(item.CallID, item.ID)
	if tid != item.CallID {
		d.notes = append(d.notes, noteToolCallIDFallback)
	}
	tu := &ir.ToolUse{
		ID:                 tid,
		Name:               item.Name,
		ItemID:             item.ID,
		ResponsesCaller:    item.Caller,
		ResponsesNamespace: item.Namespace,
		ResponsesAsync:     item.Async,
	}
	if custom {
		tu.Kind = ir.ToolCustom
	}
	return ir.Block{Type: ir.BlockToolUse, ToolUse: tu}
}

// addToolCallItem 处理 function_call / custom_tool_call 的 output_item.added：
// 正常开块并冲洗早到 pending；重复 added 不重复开块，身份冲突报 rewrote。
func (d *streamDecoder) addToolCallItem(out []ir.Event, ev wireStreamEvent, custom bool) []ir.Event {
	key := callKey(ev.OutputIndex)
	if _, exists := d.lookup(key); exists {
		if d.toolCallConflict(key, *ev.Item) {
			d.notes = append(d.notes, noteToolCallIDConflict)
		}
		return out
	}
	block := d.newToolUseBlock(*ev.Item, custom)
	idx := d.allocate(key)
	d.registerToolCall(key, ev.OutputIndex, *ev.Item)
	out = append(out, ir.Event{Type: ir.EvBlockStart, Index: idx, Block: &block})

	pend := d.takePending(ev.OutputIndex, ev.Item.ID)
	addedArgs := ev.Item.Arguments
	if custom {
		addedArgs = ev.Item.Input
	}
	payload := d.mergeAddedArgs(pend, addedArgs)
	if payload != "" {
		d.accText(idx, payload)
		out = append(out, ir.Event{Type: ir.EvToolInput, Index: idx, Text: payload})
	}
	return out
}

// finishToolCallItem 处理 output_item.done 上的工具条目：
//   - 块已开：核对 call_id/item_id，冲突则弃 done 的后缀（rewrote 不报损），一致才回补；
//   - 块未开（连 added 都没发的 done-only 上游，或只有早到 pending）：有完整身份，直接开块、
//     合并 pending 与终态入参，随后由 itemDone 尾部统一闭块。
func (d *streamDecoder) finishToolCallItem(out []ir.Event, ev wireStreamEvent, custom bool) []ir.Event {
	key := callKey(ev.OutputIndex)
	full := ev.Item.Arguments
	if custom {
		full = ev.Item.Input
	}
	if _, open := d.lookup(key); open {
		if d.toolCallConflict(key, *ev.Item) {
			d.notes = append(d.notes, noteToolCallIDConflict)
			d.takePending(ev.OutputIndex, ev.Item.ID)
			return out
		}
		return append(out, d.backfill(key, ir.BlockToolUse, full, ir.EvToolInput)...)
	}

	block := d.newToolUseBlock(*ev.Item, custom)
	idx := d.allocate(key)
	d.registerToolCall(key, ev.OutputIndex, *ev.Item)
	out = append(out, ir.Event{Type: ir.EvBlockStart, Index: idx, Block: &block})

	pend := d.takePending(ev.OutputIndex, ev.Item.ID)
	payload := full
	if payload == "" {
		payload = pendValue(pend)
	} else if pv := pendValue(pend); pv != "" && !strings.HasPrefix(full, pv) {
		d.notes = append(d.notes, noteToolPendSuperseded)
	}
	if payload != "" {
		d.accText(idx, payload)
		out = append(out, ir.Event{Type: ir.EvToolInput, Index: idx, Text: payload})
	}
	return out
}

// dropPending 在流收尾时清算从未等到身份的缓冲参数：记一条 dropped 有损说明，
// 不开无名块。无内容或已全部冲洗时静默返回。
func (d *streamDecoder) dropPending() {
	if len(d.pendingCalls) == 0 {
		return
	}
	hasContent := false
	for _, p := range d.pendingCalls {
		if pendValue(p) != "" || p.text != "" {
			hasContent = true
			break
		}
	}
	d.pendingCalls = map[string]*pendingCall{}
	if hasContent {
		d.notes = append(d.notes, noteToolPendDropped)
	}
}
