package ir

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// maxToolNameLen 是四家协议对工具名长度要求的交集。
const maxToolNameLen = 64

// nameHashLen 是超长名截断后附加的短哈希长度。
//
// 带哈希是因为纯截断会把 very_long_..._variant_a 与 very_long_..._variant_b
// 撞成同名，撞名后模型调用哪个都是错的，而这种错没有任何症状可查。
const nameHashLen = 4

// governToolDecls 治理工具声明：空名与重名丢弃，非法字符替换，超长截断。
//
// 与出站协议无关，所以放 IR 层：工具名非法对四家协议都是错，改一次全协议受益。
//
// 改写名字时同步改写消息历史里 tool_use 块的 Name，否则模型看到的历史会
// 引用一个已不存在的工具，下一轮它还会照着旧名字调。
func governToolDecls(r *Request) []string {
	if len(r.Tools) == 0 {
		return nil
	}
	var notes []string
	// renames 只为最终真正保留的工具声明登记（F-01b）：被丢弃的空名/重名
	// 声明绝不登记映射，防止历史里属于被丢弃工具的调用被改指到同名存活工具。
	renames := map[string]string{}
	seen := map[string]bool{}
	seenOrig := map[string]bool{}
	reserved := map[string]bool{}
	for _, t := range r.Tools {
		if strings.TrimSpace(t.Name) != "" {
			reserved[sanitizeToolName(t.Name)] = true
		}
	}
	kept := make([]Tool, 0, len(r.Tools))

	for _, t := range r.Tools {
		orig := t.Name
		if strings.TrimSpace(orig) == "" {
			notes = append(notes, "dropped a tool declaration with an empty name")
			continue
		}
		name := sanitizeToolName(orig)
		if seen[name] {
			if seenOrig[orig] {
				// 完全同名的重复声明：保留首个，历史同名引用自然指向存活的首个。
				notes = append(notes, fmt.Sprintf(
					"dropped a duplicate tool declaration named %q, kept the first", name))
				continue
			}
			// 不同原名清洗后撞名（如 "a_b" 与 "a b"）：不丢弃任何一家，
			// 按 §21 规则加确定性哈希后缀让两家同时存活，并单独登记
			// orig→新名 映射，历史调用各自指向原工具，绝不串台（F-01b）。
			unique := uniqueToolName(name, orig, seen, reserved)
			notes = append(notes, fmt.Sprintf(
				"rewrote colliding tool name %q to %q (deterministic hash suffix to avoid duplicate %q)", orig, unique, name))
			name = unique
		} else if name != orig {
			notes = append(notes, fmt.Sprintf(
				"rewrote tool name %q to %q (illegal characters or over %d bytes)", orig, name, maxToolNameLen))
		}
		seen[name] = true
		seenOrig[orig] = true
		if name != orig {
			renames[orig] = name
		}
		t.Name = name
		kept = append(kept, t)
	}

	if len(notes) == 0 {
		return nil
	}
	r.Tools = kept
	applyToolRenames(r, renames)
	return notes
}

// uniqueToolName 生成不与现有或预留声明冲突且不超过 maxToolNameLen 的确定性名字。
func uniqueToolName(base, orig string, seen, reserved map[string]bool) string {
	for salt := 0; ; salt++ {
		seed := orig
		if salt > 0 {
			seed = fmt.Sprintf("%s#%d", orig, salt)
		}
		sum := sha256.Sum256([]byte(seed))
		suffix := "_" + hex.EncodeToString(sum[:])[:nameHashLen]
		keep := maxToolNameLen - len(suffix)
		prefix := base
		if len(prefix) > keep {
			prefix = prefix[:keep]
		}
		cand := prefix + suffix
		if !seen[cand] && !reserved[cand] {
			return cand
		}
	}
}

// sanitizeToolName 把名字压进合法字符集与长度上限。
func sanitizeToolName(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range name {
		if isLegalToolNameRune(r) {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if len(out) <= maxToolNameLen {
		return out
	}
	sum := sha256.Sum256([]byte(name))
	suffix := hex.EncodeToString(sum[:])[:nameHashLen]
	return out[:maxToolNameLen-nameHashLen-1] + "_" + suffix
}

// isLegalToolNameRune 给出四家协议接受的字符集交集。
func isLegalToolNameRune(r rune) bool {
	switch {
	case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		return true
	case r == '_', r == '-', r == '.':
		return true
	default:
		return false
	}
}

// applyToolRenames 把改写同步到 tool_choice 与消息历史里的 tool_use 块。
//
// 两处同在一个函数里，不拆开：漏掉任一处的症状都是「模型看到的名字与它
// 被要求调的名字不一致」，而两处的修法完全一样，分开写只会让下一个人补了
// 一处忘了另一处。
func applyToolRenames(r *Request, renames map[string]string) {
	if len(renames) == 0 {
		return
	}
	// tool_choice 不跟着改的后果最隐蔽：出站整形随后会发现它指向一个
	// 「未声明的工具」而降级成 auto，于是客户端的「必须调这个工具」
	// 变成「模型自己决定」——上游正常回一段文本，没有任何报错。
	if r.ToolChoice != nil {
		if r.ToolChoice.Mode == ToolChoiceTool {
			if to, ok := renames[r.ToolChoice.Name]; ok {
				r.ToolChoice.Name = to
			}
		}
		// F-01a：AllowedTools 白名单必须同步改名并去重，否则后续
		// enforceToolAllowlist 按旧名交集会误清空原本允许的工具。
		if len(r.ToolChoice.AllowedTools) > 0 {
			allowed := make([]string, 0, len(r.ToolChoice.AllowedTools))
			seenAllowed := map[string]bool{}
			for _, name := range r.ToolChoice.AllowedTools {
				if to, ok := renames[name]; ok {
					name = to
				}
				if !seenAllowed[name] {
					seenAllowed[name] = true
					allowed = append(allowed, name)
				}
			}
			r.ToolChoice.AllowedTools = allowed
		}
		// 同族逐字回写的 Raw 指名选择器若引用被改名工具，必须同步其 name：
		// 编码器 Raw 优先于结构化 Name 回写，漏改会把旧名发到上游造成
		// tool_choice 指向未声明工具。新字节另起切片，不改共享底稿。
		if len(r.ToolChoice.Raw) > 0 {
			var obj map[string]any
			if err := json.Unmarshal(r.ToolChoice.Raw, &obj); err == nil && obj != nil {
				changed := false
				if name, ok := obj["name"].(string); ok {
					if to, hit := renames[name]; hit {
						obj["name"] = to
						changed = true
					}
				}
				if cobj, ok := obj["custom"].(map[string]any); ok {
					if cname, ok := cobj["name"].(string); ok {
						if to, hit := renames[cname]; hit {
							cobj["name"] = to
							changed = true
						}
					}
				}
				if changed {
					if raw, err := json.Marshal(obj); err == nil {
						r.ToolChoice.Raw = raw
					}
				}
			}
		}
	}
	for mi := range r.Messages {
		for bi := range r.Messages[mi].Content {
			b := &r.Messages[mi].Content[bi]
			if b.Type != BlockToolUse || b.ToolUse == nil {
				continue
			}
			if to, ok := renames[b.ToolUse.Name]; ok {
				b.ToolUse.Name = to
			}
		}
	}
}
