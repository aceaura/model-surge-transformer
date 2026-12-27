package responses

import (
	"sort"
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
	noteToolUnnamedDropped = "dropped unnamed tool call (upstream closed without ever supplying a tool name)"
)

// unnamedTool 存 output_item.added 里 name 尚为空、推迟到 done 或 completed 快照补名的工具条目。
type unnamedTool struct {
	oi     int
	custom bool
	item   wireRespItem
}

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
			delete(d.toolArgBase, key)
			delete(d.toolArgReplay, key)
			return append(out, d.backfill(key, ir.BlockToolUse, val, ir.EvToolInput)...)
		}
		if val != "" {
			if base, ok := d.toolArgBase[key]; ok && base != "" {
				cand := d.toolArgReplay[key] + val
				switch {
				case strings.HasPrefix(base, cand):
					// 增量帧仍是在重放开块时已下发的初值前缀：不重复下发。
					if len(cand) >= len(base) {
						delete(d.toolArgBase, key)
						delete(d.toolArgReplay, key)
					} else {
						if d.toolArgReplay == nil {
							d.toolArgReplay = map[string]string{}
						}
						d.toolArgReplay[key] = cand
					}
					return out
				case strings.HasPrefix(cand, base):
					// 重放追平初值后继续下发的新后缀：只下发超出初值的部分。
					val = cand[len(base):]
				}
				delete(d.toolArgBase, key)
				delete(d.toolArgReplay, key)
			}
			if val != "" {
				d.accText(idx, val)
				out = append(out, ir.Event{Type: ir.EvToolInput, Index: idx, Text: val})
			}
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
	d.sawToolCall = true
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
	if strings.TrimSpace(ev.Item.Name) == "" {
		// 非规范上游在 added 里先占位、name 留空，到 done 或 completed 快照才补名。
		// 空名工具块一旦下发（如 Anthropic tool_use）客户端无法修正，故先挂起：
		// 后续 arguments/input 增量照常进 pendingCalls，等身份齐了再开块冲洗。
		if d.unnamedTools == nil {
			d.unnamedTools = map[string]unnamedTool{}
		}
		d.unnamedTools[key] = unnamedTool{oi: ev.OutputIndex, custom: custom, item: *ev.Item}
		if ev.Item.ID != "" {
			if d.itemIDOutput == nil {
				d.itemIDOutput = map[string]int{}
			}
			d.itemIDOutput[ev.Item.ID] = ev.OutputIndex
		}
		addedArgs := ev.Item.Arguments
		if custom {
			addedArgs = ev.Item.Input
		}
		if addedArgs != "" {
			_ = d.routeToolDelta(ev, addedArgs, false, custom)
		}
		return out
	}
	delete(d.unnamedTools, key)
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
		if d.toolArgBase == nil {
			d.toolArgBase = map[string]string{}
		}
		d.toolArgBase[key] = payload
	}
	return out
}

// finishToolCallItem 处理 output_item.done 上的工具条目：
//   - 块已开：核对 call_id/item_id，冲突则弃 done 的后缀（rewrote 不报损），一致才回补；
//   - 块未开（连 added 都没发的 done-only 上游，或只有早到 pending）：有完整身份，直接开块、
//     合并 pending 与终态入参，随后由 itemDone 尾部统一闭块。
func (d *streamDecoder) finishToolCallItem(out []ir.Event, ev wireStreamEvent, custom bool) []ir.Event {
	oi := d.callOutputIndex(ev)
	key := callKey(oi)
	// 槽位块已闭合时，重复的 output_item.done 或下标错位的 response.completed
	// 快照不得再开同 call_id 的新块（无名工具补名路径由 resolveUnnamedTools
	// 在调用前显式清除 d.closed，不受影响）。
	if _, closed := d.closed[key]; closed {
		return out
	}
	full := ev.Item.Arguments
	if custom {
		full = ev.Item.Input
	}
	if _, open := d.lookup(key); !open && strings.TrimSpace(ev.Item.Name) == "" {
		// done 也没给名（含 done-only 无名条目）：把 done 的终态入参记到挂起条目，
		// 继续等 completed 快照补名。
		if d.unnamedTools == nil {
			d.unnamedTools = map[string]unnamedTool{}
		}
		u := d.unnamedTools[key]
		u.oi = oi
		u.custom = custom
		u.item = *ev.Item
		d.unnamedTools[key] = u
		return out
	}
	delete(d.unnamedTools, key)
	if _, open := d.lookup(key); open {
		if d.toolCallConflict(key, *ev.Item) {
			d.notes = append(d.notes, noteToolCallIDConflict)
			d.takePending(oi, ev.Item.ID)
			return out
		}
		return append(out, d.backfill(key, ir.BlockToolUse, full, ir.EvToolInput)...)
	}

	block := d.newToolUseBlock(*ev.Item, custom)
	idx := d.allocate(key)
	d.registerToolCall(key, oi, *ev.Item)
	out = append(out, ir.Event{Type: ir.EvBlockStart, Index: idx, Block: &block})

	pend := d.takePending(oi, ev.Item.ID)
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

// resolveUnnamedTools 在 response.completed 快照上用终态 output 给推迟的无名工具补名开块。
// 快照里仍无名或快照里找不到的条目不开空名块，统一计 dropped 注记并清掉关联缓冲。
func (d *streamDecoder) resolveUnnamedTools(ev wireStreamEvent) []ir.Event {
	if len(d.unnamedTools) == 0 {
		return nil
	}
	var out []ir.Event
	resolved := map[string]bool{}
	dropNoteNeeded := false
	if ev.Response != nil {
		keys := make([]string, 0, len(d.unnamedTools))
		for k := range d.unnamedTools {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for i, item := range ev.Response.Output {
			if item.Type != itemFunctionCall && item.Type != itemCustomToolCall {
				continue
			}
			matched := ""
			if k := callKey(i); !resolved[k] {
				if _, ok := d.unnamedTools[k]; ok {
					matched = k
				}
			}
			if matched == "" {
				for _, k := range keys {
					if resolved[k] {
						continue
					}
					it := d.unnamedTools[k].item
					if (item.ID != "" && item.ID == it.ID) || (item.CallID != "" && item.CallID == it.CallID) {
						matched = k
						break
					}
				}
			}
			if matched == "" {
				continue
			}
			u := d.unnamedTools[matched]
			resolved[matched] = true
			delete(d.unnamedTools, matched)
			if strings.TrimSpace(item.Name) == "" {
				delete(d.pendingCalls, matched)
				d.closed[matched] = struct{}{}
				dropNoteNeeded = true
				continue
			}
			delete(d.closed, matched)
			copyItem := item
			syn := wireStreamEvent{OutputIndex: u.oi, ItemID: copyItem.ID, Item: &copyItem}
			out = d.finishToolCallItem(out, syn, u.custom)
		}
	}
	if len(d.unnamedTools) > 0 {
		dropNoteNeeded = true
	}
	if dropNoteNeeded {
		d.notes = append(d.notes, noteToolUnnamedDropped)
	}
	for k := range d.unnamedTools {
		delete(d.pendingCalls, k)
		d.closed[k] = struct{}{}
	}
	d.unnamedTools = nil
	return out
}

func (d *streamDecoder) dropUnnamedTools() {
	if len(d.unnamedTools) == 0 {
		return
	}
	for k := range d.unnamedTools {
		delete(d.pendingCalls, k)
	}
	d.unnamedTools = nil
	d.notes = append(d.notes, noteToolUnnamedDropped)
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
