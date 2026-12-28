package codec

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// strictToolNameMaxLen 是 Anthropic 与 OpenAI 函数工具名共有的字节上限。
const strictToolNameMaxLen = 64

// validRestrictedToolName 判工具名是否严格落在 ^[a-zA-Z0-9_-]{1,64}$ 内。
func validRestrictedToolName(name string) bool {
	if name == "" || len(name) > strictToolNameMaxLen {
		return false
	}
	for i := 0; i < len(name); i++ {
		if !isToolIDChar(name[i]) {
			return false
		}
	}
	return true
}

// cleanRestrictedToolName 把非法字符替换为 _，超长按原名字节加 4 位哈希后缀截断。
func cleanRestrictedToolName(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	for i := 0; i < len(name); i++ {
		if isToolIDChar(name[i]) {
			b.WriteByte(name[i])
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if len(out) <= strictToolNameMaxLen {
		return out
	}
	sum := sha256.Sum256([]byte(name))
	suffix := "_" + hex.EncodeToString(sum[:])[:toolIDHashLen]
	return out[:strictToolNameMaxLen-len(suffix)] + suffix
}

// uniqueRestrictedToolName 生成不与已用名或合法原名预留集冲突的确定性名字。
func uniqueRestrictedToolName(base, orig string, seen, reserved map[string]bool) string {
	for salt := 0; salt < maxIDCollisionRetries; salt++ {
		seed := orig
		if salt > 0 {
			seed = fmt.Sprintf("%s#%d", orig, salt)
		}
		sum := sha256.Sum256([]byte(seed))
		suffix := "_" + hex.EncodeToString(sum[:])[:toolIDHashLen]
		prefix := base
		if len(prefix) > strictToolNameMaxLen-len(suffix) {
			prefix = prefix[:strictToolNameMaxLen-len(suffix)]
		}
		cand := prefix + suffix
		if !seen[cand] && !reserved[cand] {
			return cand
		}
	}
	return base
}

func uniqueToolNameWithLimit(base, orig string, seen, reserved map[string]bool, maxLen int) string {
	for salt := 0; salt < maxIDCollisionRetries; salt++ {
		seed := orig
		if salt > 0 {
			seed = fmt.Sprintf("%s#%d", orig, salt)
		}
		sum := sha256.Sum256([]byte(seed))
		suffix := "_" + hex.EncodeToString(sum[:])[:toolIDHashLen]
		prefix := base
		if len(prefix) > maxLen-len(suffix) {
			prefix = prefix[:maxLen-len(suffix)]
		}
		cand := prefix + suffix
		if !seen[cand] && !reserved[cand] {
			return cand
		}
	}
	return base
}

const geminiToolNameMaxLen = 128

func isGeminiToolNameChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') ||
		b == '_' || b == '.' || b == ':' || b == '-'
}

func validGeminiToolName(name string) bool {
	if name == "" || len(name) > geminiToolNameMaxLen {
		return false
	}
	first := name[0]
	if !(first == '_' || (first >= 'a' && first <= 'z') || (first >= 'A' && first <= 'Z')) {
		return false
	}
	for i := 1; i < len(name); i++ {
		if !isGeminiToolNameChar(name[i]) {
			return false
		}
	}
	return true
}

func cleanGeminiToolName(name string) string {
	var b strings.Builder
	b.Grow(len(name) + 1)
	for i := 0; i < len(name); i++ {
		if isGeminiToolNameChar(name[i]) {
			b.WriteByte(name[i])
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" {
		out = "_"
	}
	first := out[0]
	if !(first == '_' || (first >= 'a' && first <= 'z') || (first >= 'A' && first <= 'Z')) {
		out = "_" + out
	}
	if len(out) <= geminiToolNameMaxLen {
		return out
	}
	sum := sha256.Sum256([]byte(name))
	suffix := "_" + hex.EncodeToString(sum[:])[:toolIDHashLen]
	return out[:geminiToolNameMaxLen-len(suffix)] + suffix
}

// shapeToolNameCharset 把函数工具名收敛到 ^[a-zA-Z0-9_-]{1,64}$（R9-12a）。
//
// IR 的 Sanitize 刻意保留 . 供 Gemini 使用，而 Anthropic 与 OpenAI 三家都会
// 因工具名里的点直接回 400。这里在协议整形层按能力位清洗，不同原名清洗后
// 撞名时加哈希后缀同时保留；同步改写 tool_choice、AllowedTools、同族 Raw
// 选择器与历史 tool_use.name，保持模型所见名字与声明一致。
func shapeToolNameCharset(req *ir.Request, caps Capabilities, c *noteCollector) {
	renames, _ := ToolNameRewrites(req, caps)
	if len(renames) == 0 {
		return
	}
	for i := range req.Tools {
		t := &req.Tools[i]
		if t.ServerType != "" {
			continue
		}
		if to, ok := renames[t.Name]; ok {
			t.Name = to
		}
	}
	applyToolNameRenames(req, renames, c.name != ProtocolResponses)
	origs := make([]string, 0, len(renames))
	for from := range renames {
		origs = append(origs, from)
	}
	// 稳定且低噪：一次整形汇总报一条 info，不拆成 N 条近似注记。
	pattern := "^[a-zA-Z0-9_-]{1,64}$"
	if caps.ToolNameGeminiPattern && !caps.ToolNameCharsetRestricted {
		pattern = "^[a-zA-Z_][a-zA-Z0-9_.:-]{0,127}$"
	}
	c.rewrite("tool name", fmt.Sprintf(
		"tool names %s were rewritten to %s to match %s and synced to tool_choice and tool call history",
		joinQuotedToolNames(origs, renames, false), joinQuotedToolNames(origs, renames, true), pattern))
}

// ToolNameRewrites 计算目标协议工具名清洗的 (forward, reverse) 映射。
//
// forward[orig] = wireName 仅收录被改写的工具名；reverse[wireName] = orig 是其逆表。
// 与 shapeToolNameCharset 完全同源（同一套清洗与去重算法），因此调用方可在原请求上
// 预计算 reverse，并在上游响应/流桥出口把被改写的工具名还原回客户端原名。
//
// 合法原名先全部进 reserved 占位，被改写的 wireName 绝不会撞上任何合法原名，
// 因此 reverse 还原只会命中真正改过的名字（例如 foo_bar 不会误翻成 foo/bar）。
func ToolNameRewrites(req *ir.Request, caps Capabilities) (forward, reverse map[string]string) {
	if req == nil || len(req.Tools) == 0 || (!caps.ToolNameCharsetRestricted && !caps.ToolNameGeminiPattern) {
		return nil, nil
	}
	geminiMode := caps.ToolNameGeminiPattern && !caps.ToolNameCharsetRestricted
	validFn := validRestrictedToolName
	cleanFn := cleanRestrictedToolName
	maxLen := strictToolNameMaxLen
	if geminiMode {
		validFn = validGeminiToolName
		cleanFn = cleanGeminiToolName
		maxLen = geminiToolNameMaxLen
	}
	reserved := map[string]bool{}
	for _, t := range req.Tools {
		if t.ServerType == "" && validFn(t.Name) {
			reserved[t.Name] = true
		}
	}
	seen := map[string]bool{}
	renames := map[string]string{}
	for _, t := range req.Tools {
		if t.ServerType != "" || t.Name == "" {
			continue
		}
		orig := t.Name
		if validFn(orig) {
			seen[orig] = true
			continue
		}
		if _, done := renames[orig]; done {
			continue
		}
		base := cleanFn(orig)
		name := base
		if seen[name] || reserved[name] {
			name = uniqueToolNameWithLimit(base, orig, seen, reserved, maxLen)
		}
		seen[name] = true
		renames[orig] = name
	}
	if len(renames) == 0 {
		return nil, nil
	}
	rev := make(map[string]string, len(renames))
	for orig, wireName := range renames {
		rev[wireName] = orig
	}
	return renames, rev
}

// RestoreToolNamesInEvents 把事件流里命中 reverse 的工具调用名还原成客户端原名，
// 返回还原次数。只改 ToolUse 携带者（EvBlockStart 等带 Block.ToolUse 的事件）。
func RestoreToolNamesInEvents(evs []ir.Event, reverse map[string]string) int {
	if len(reverse) == 0 {
		return 0
	}
	n := 0
	for i := range evs {
		b := evs[i].Block
		if b == nil || b.ToolUse == nil {
			continue
		}
		if orig, ok := reverse[b.ToolUse.Name]; ok {
			b.ToolUse.Name = orig
			n++
		}
	}
	return n
}

// RestoreToolNamesInResponse 把非流式响应内容块里命中 reverse 的工具调用名还原。
func RestoreToolNamesInResponse(resp *ir.Response, reverse map[string]string) int {
	if resp == nil || len(reverse) == 0 {
		return 0
	}
	n := 0
	for i := range resp.Content {
		tu := resp.Content[i].ToolUse
		if tu == nil {
			continue
		}
		if orig, ok := reverse[tu.Name]; ok {
			tu.Name = orig
			n++
		}
	}
	return n
}

func joinQuotedToolNames(origs []string, renames map[string]string, values bool) string {
	parts := make([]string, 0, len(origs))
	// 按原名排序保证注记确定性（noteCollector 只排序注记文本，不排序内部列表）。
	sorted := append([]string(nil), origs...)
	sort.Strings(sorted)
	for _, from := range sorted {
		if values {
			parts = append(parts, fmt.Sprintf("%q", renames[from]))
		} else {
			parts = append(parts, fmt.Sprintf("%q", from))
		}
	}
	return strings.Join(parts, ", ")
}

// applyToolNameRenames 同步改写指名选择、白名单与消息历史里的工具名。
// crossNamespace 为真（非 Responses 目标）时，带 ResponsesNamespace 的历史调用
// 出站会经 CrossFamilyToolUseName 拼成限定名，须按限定名查改写表。
func applyToolNameRenames(req *ir.Request, renames map[string]string, crossNamespace bool) {
	if len(renames) == 0 {
		return
	}
	if tc := req.ToolChoice; tc != nil {
		if tc.Mode == ir.ToolChoiceTool {
			if to, ok := renames[tc.Name]; ok {
				tc.Name = to
			}
		}
		if len(tc.AllowedTools) > 0 {
			allowed := make([]string, 0, len(tc.AllowedTools))
			seenAllowed := map[string]bool{}
			for _, name := range tc.AllowedTools {
				if to, ok := renames[name]; ok {
					name = to
				}
				if !seenAllowed[name] {
					seenAllowed[name] = true
					allowed = append(allowed, name)
				}
			}
			tc.AllowedTools = allowed
		}
		// 同族逐字回写的 Raw 指名选择器若指向被改名的工具，同步其 name
		//（含 chat 嵌套 custom 变体的 custom.name），否则会把旧名发给上游
		// 或让 rawToolChoiceAlive 误判它指向未声明工具。未命中不改字节。
		if len(tc.Raw) > 0 {
			var obj map[string]any
			if err := json.Unmarshal(tc.Raw, &obj); err == nil && obj != nil {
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
						tc.Raw = raw
					}
				}
			}
		}
	}
	for mi := range req.Messages {
		for bi := range req.Messages[mi].Content {
			b := &req.Messages[mi].Content[bi]
			if b.Type != ir.BlockToolUse || b.ToolUse == nil {
				continue
			}
			if crossNamespace && b.ToolUse.Kind != ir.ToolCustom && b.ToolUse.ResponsesNamespace != "" {
				// 声明侧已按 <ns>__<child> 展开名清洗改名，历史侧若只按裸子名查表会漏改，
				// 把旧的带点名发给上游、与已改名声明错位。命中后写回扁平改写名并清空
				// 命名空间，避免 CrossFamilyToolUseName 二次拼接（Responses 同族不进来）。
				if to, ok := renames[CrossFamilyToolUseName(b.ToolUse)]; ok {
					b.ToolUse.Name = to
					b.ToolUse.ResponsesNamespace = ""
					continue
				}
			}
			if to, ok := renames[b.ToolUse.Name]; ok {
				b.ToolUse.Name = to
			}
		}
	}
}
