package codec

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// maxIDCollisionRetries 是收敛结果撞车后的重取上限。
// 放弃优于死循环：放弃时保留原 id，配对关系至少仍然成立。
const maxIDCollisionRetries = 16

// shapeToolIDs 把工具调用 id 收敛到本协议的字符集与长度约束以内。
//
// 长度上限为零且未开字符集约束时跳过长度收敛：没有实测证据的上限是猜的，
// 按猜的值改写 id 只会把本来能过的请求改坏。
//
// 合成 id 的省略不在这里做——那是 wire 层的事（见 gemini 的 outboundToolID）。
func shapeToolIDs(req *ir.Request, caps Capabilities, c *noteCollector) {
	if caps.ToolIDCharsetRestricted {
		shapeToolIDCharset(req, c)
	}
	if caps.MaxToolIDLen <= 0 {
		return
	}

	// 先收集所有已占用的 id：收敛结果不能撞上任何一个既有 id，
	// 撞上就等于把两次调用并成一次，客户端会把两份入参串成非法 JSON。
	taken := map[string]bool{}
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.Type == ir.BlockToolUse && b.ToolUse != nil {
				taken[b.ToolUse.ID] = true
			}
		}
	}

	renames := map[string]string{}
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.Type != ir.BlockToolUse || b.ToolUse == nil {
				continue
			}
			id := b.ToolUse.ID
			if len(id) <= caps.MaxToolIDLen || renames[id] != "" {
				continue
			}
			if base := stripThoughtSigSuffix(id); base != "" && len(base) <= caps.MaxToolIDLen && !taken[base] {
				renames[id] = base
				taken[base] = true
				c.rewrite("tool call id", "the call id is longer than this protocol accepts")
				continue
			}
			short := uniqueShortID(id, caps.MaxToolIDLen, taken)
			if short == id {
				// 重试用尽：保留原 id。发一个可能超限的 id 比发一个
				// 与别的调用撞号的 id 好——后者会让入参串味。
				continue
			}
			renames[id] = short
			taken[short] = true
			c.rewrite("tool call id", "the call id is longer than this protocol accepts")
		}
	}
	if len(renames) == 0 {
		return
	}
	applyToolIDRenames(req, renames)
}

// validRestrictedToolID 判 id 是否严格落在 ^[a-zA-Z0-9_-]+$ 内。
func validRestrictedToolID(id string) bool {
	if id == "" {
		return false
	}
	for i := 0; i < len(id); i++ {
		if !isToolIDChar(id[i]) {
			return false
		}
	}
	return true
}

func isToolIDChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
		(c >= '0' && c <= '9') || c == '_' || c == '-'
}

// cleanRestrictedToolID 剥掉 __thought__ 签名尾并把非法字节替换为 _。
func cleanRestrictedToolID(id string) string {
	if idx := strings.Index(id, "__thought__"); idx >= 0 {
		id = id[:idx]
	}
	var b strings.Builder
	b.Grow(len(id))
	for i := 0; i < len(id); i++ {
		if isToolIDChar(id[i]) {
			b.WriteByte(id[i])
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" {
		out = "call_tool"
	}
	return out
}

// uniqueCharsetToolID 在 base 撞车或为空时按原 id 哈希加尾去重。
func uniqueCharsetToolID(base, orig string, taken map[string]bool) string {
	if base != "" && !taken[base] {
		return base
	}
	for salt := 0; salt < maxIDCollisionRetries; salt++ {
		sum := sha256.Sum256([]byte(fmt.Sprintf("%s#%d", orig, salt)))
		cand := base + "_" + hex.EncodeToString(sum[:])[:toolIDHashLen]
		if !taken[cand] {
			return cand
		}
	}
	return base
}

// shapeToolIDCharset 清洗不合 ^[a-zA-Z0-9_-]+$ 的调用 id 并同步两侧配对（R9-05）。
// 非空原 id 通过 renames 表整体改写，保证两个不同原 id 不会撞成同一个新 id；
// 空原 id 逐块单独发唯一新 id，避免把两个无名调用并成一次。
func shapeToolIDCharset(req *ir.Request, c *noteCollector) {
	taken := map[string]bool{}
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.Type == ir.BlockToolUse && b.ToolUse != nil && b.ToolUse.ID != "" {
				taken[b.ToolUse.ID] = true
			}
		}
	}
	renames := map[string]string{}
	emptySeq := 0
	for mi := range req.Messages {
		for bi := range req.Messages[mi].Content {
			b := &req.Messages[mi].Content[bi]
			if b.Type != ir.BlockToolUse || b.ToolUse == nil || validRestrictedToolID(b.ToolUse.ID) {
				continue
			}
			orig := b.ToolUse.ID
			if orig == "" {
				emptySeq++
				base := fmt.Sprintf("call_tool_%d", emptySeq)
				nid := uniqueCharsetToolID(base, fmt.Sprintf("empty#%d.%d", mi, bi), taken)
				b.ToolUse.ID = nid
				taken[nid] = true
				continue
			}
			if _, done := renames[orig]; done {
				continue
			}
			nid := uniqueCharsetToolID(cleanRestrictedToolID(orig), orig, taken)
			renames[orig] = nid
			taken[nid] = true
		}
	}
	if len(renames) > 0 {
		applyToolIDRenames(req, renames)
	}
	if len(renames) > 0 || emptySeq > 0 {
		// 配对同步改写，语义不丢：记 rewrote（无损信息级），不报成 dropped。
		c.rewrite("tool call id", "tool_use.id only allows letters, digits, _ and -, "+
			"so tool call ids and their matching tool_result ids were rewritten to match")
	}
}

// uniqueShortID 收敛 id 并避开已占用的结果。
func uniqueShortID(id string, max int, taken map[string]bool) string {
	for salt := 0; salt < maxIDCollisionRetries; salt++ {
		short := shortenToolID(id, max, salt)
		if short == id || !taken[short] {
			return short
		}
	}
	return id
}

// applyToolIDRenames 同步改写调用与结果两侧。
//
// 只改一侧会让配对断开，上游拿到一个指向不存在调用的结果，
// 整轮请求被拒——比 id 超限更糟。
func applyToolIDRenames(req *ir.Request, renames map[string]string) {
	for mi := range req.Messages {
		for bi := range req.Messages[mi].Content {
			b := &req.Messages[mi].Content[bi]
			switch {
			case b.Type == ir.BlockToolUse && b.ToolUse != nil:
				if to := renames[b.ToolUse.ID]; to != "" {
					b.ToolUse.ID = to
				}
			case b.Type == ir.BlockToolResult && b.ToolResult != nil:
				if to := renames[b.ToolResult.ToolUseID]; to != "" {
					b.ToolResult.ToolUseID = to
				}
			}
		}
	}
}

// stripThoughtSigSuffix 剥掉 __thought__ 起的思考签名后缀（若有）。
func stripThoughtSigSuffix(id string) string {
	idx := strings.Index(id, "__thought__")
	if idx <= 0 {
		return ""
	}
	return id[:idx]
}

// shapeResponsesItemIDs 把前缀不符合 OpenAI 条目 id 规则的 ItemID 清空：
// function_call 的 id 必须以 fc 开头、custom_tool_call 以 ctc 开头，而 id 在
// 输入条目上可选——置空后编码器省略该键，call_id 配对不受影响。
func shapeResponsesItemIDs(req *ir.Request, c *noteCollector) {
	for mi := range req.Messages {
		for bi := range req.Messages[mi].Content {
			b := &req.Messages[mi].Content[bi]
			if b.Type != ir.BlockToolUse || b.ToolUse == nil || b.ToolUse.ItemID == "" {
				continue
			}
			prefix := "fc"
			if b.ToolUse.Kind == ir.ToolCustom {
				prefix = "ctc"
			}
			if !strings.HasPrefix(b.ToolUse.ItemID, prefix) {
				b.ToolUse.ItemID = ""
				c.rewrite("tool item id", "function_call item id must start with fc and custom_tool_call with ctc; omitted non-matching item id while call_id keeps pairing")
			}
		}
	}
}
