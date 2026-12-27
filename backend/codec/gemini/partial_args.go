package gemini

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
)

// partialToolSlot 是一个正在流式增量组装的 Gemini progressive functionCall 块。
// 每帧 functionCall 可能只带 partialArgs 子段与 willContinue 标记；在 IR 内
// 聚合成单个工具块（EvBlockStart → EvToolInput* → EvBlockStop），客户端看到的是
// 连续完整的 partial_json 片段，而不是一组无法拼装的函数名碎片。
type partialToolSlot struct {
	blockIndex int
	name       string
	wireID     string
	blockID    string
	acc        *geminiJSONAccumulator
}

const noteGeminiOrphanPartialArgs = "dropped Gemini partialArgs continuation frame(s) that arrived without an open progressive functionCall slot"

// geminiPartialStackEntry 记录 JSON 输出里当前未闭合的容器。
// 第 0 项永远是根对象 `{`（首个值写入时压栈）。
type geminiPartialStackEntry struct {
	segment    any // string（对象键）或 int（数组下标）
	isArray    bool
	childCount int
}

// geminiJSONAccumulator 是 Vercel packages/google GoogleJSONAccumulator 的 Go 移植：
// 按 jsonPath 把 Google progressive tool args 的 partialArgs 子段增量组装成 JSON 文本
// 增量。textDelta 顺序拼接加上 closingDelta 恰好等于完整的 JSON 对象字符串。
//
// 与 Vercel 版唯一实现差异：closingDelta 直接由当前未闭合的字符串与 pathStack
// 推导（而非 finalJSON.slice(jsonText.length)），从而不受 Go map 序列化键排序影响，
// 且遇到外部提前关块（terminal shell）也能给出合法闭合后缀。
type geminiJSONAccumulator struct {
	accumulated map[string]any
	pathStack   []geminiPartialStackEntry
	stringOpen  bool
}

func newGeminiJSONAccumulator() *geminiJSONAccumulator {
	return &geminiJSONAccumulator{accumulated: map[string]any{}}
}

// allPartialArgsDone 对齐 Vercel partialArgs.every(a => a.willContinue !== true)：
// 空 partialArgs 列表同样返回 true。
func allPartialArgsDone(args []wirePartialArg) bool {
	for _, a := range args {
		if a.WillContinue != nil && *a.WillContinue {
			return false
		}
	}
	return true
}

func jsonQuoteString(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	out := strings.TrimSuffix(buf.String(), "\n")
	return out
}

func (a *geminiJSONAccumulator) processPartialArgs(partialArgs []wirePartialArg) string {
	var delta strings.Builder
	for _, arg := range partialArgs {
		val, valueJSON, hasValue := resolvePartialArgValue(arg)
		isArrayTerminator := !hasValue && strings.HasSuffix(arg.JSONPath, "[]")
		isObjectTerminator := !hasValue && strings.HasSuffix(arg.JSONPath, "{}")
		jsonPath := arg.JSONPath
		if isArrayTerminator || isObjectTerminator {
			jsonPath = jsonPath[:len(jsonPath)-2]
		}
		rawPath := strings.TrimPrefix(jsonPath, "$.")
		if rawPath == "" || rawPath == "$" {
			continue
		}

		segments := parseGeminiJSONPath(rawPath)
		if !normalizeAndCheckGeminiIndexes(a.accumulated, segments) {
			continue
		}

		existing, exists := getGeminiNestedValue(a.accumulated, segments)
		isStringContinuation := arg.StringValue != nil && exists

		if isStringContinuation {
			quoted := jsonQuoteString(*arg.StringValue)
			inner := quoted[1 : len(quoted)-1]
			existingStr, _ := existing.(string)
			a.accumulated = setGeminiPath(a.accumulated, segments, existingStr+*arg.StringValue).(map[string]any)
			delta.WriteString(inner)
			if arg.WillContinue == nil || !*arg.WillContinue {
				delta.WriteString(a.closeOpenString())
			}
			continue
		}

		if !hasValue {
			if exists {
				if _, ok := existing.(string); ok && (arg.WillContinue == nil || !*arg.WillContinue) {
					delta.WriteString(a.closeOpenString())
				}
				continue
			}
			if arg.WillContinue != nil && *arg.WillContinue {
				continue
			}
			empty := any(map[string]any{})
			if isArrayTerminator {
				empty = []any{}
			}
			a.accumulated = setGeminiPath(a.accumulated, segments, empty).(map[string]any)
			delta.WriteString(a.emitContainer(segments, isArrayTerminator))
			continue
		}

		a.accumulated = setGeminiPath(a.accumulated, segments, val).(map[string]any)
		delta.WriteString(a.emitNavigationTo(segments, arg, valueJSON))
	}
	return delta.String()
}

// closingDelta 返回让当前已输出 JSON 文本成为完整合法 JSON 对象所需的闭合后缀。
// 若从未写过任何字段（例如 progressive 调用只有 name 就直接遇到收尾空壳），补 "{}"。
func (a *geminiJSONAccumulator) closingDelta() string {
	if len(a.pathStack) == 0 {
		return "{}"
	}
	var b strings.Builder
	b.WriteString(a.closeOpenString())
	b.WriteString(a.closeDownTo(1))
	// 弹掉根容器并闭合根 `}`。
	a.pathStack = a.pathStack[:0]
	b.WriteByte('}')
	return b.String()
}

func (a *geminiJSONAccumulator) closeOpenString() string {
	if !a.stringOpen {
		return ""
	}
	a.stringOpen = false
	return `"`
}

func (a *geminiJSONAccumulator) ensureRoot() string {
	if len(a.pathStack) == 0 {
		a.pathStack = append(a.pathStack, geminiPartialStackEntry{segment: "", isArray: false, childCount: 0})
		return "{"
	}
	return ""
}

func (a *geminiJSONAccumulator) emitNavigationTo(targetSegments []any, arg wirePartialArg, valueJSON string) string {
	var b strings.Builder
	b.WriteString(a.closeOpenString())
	b.WriteString(a.ensureRoot())

	targetContainer := targetSegments[:len(targetSegments)-1]
	leafSegment := targetSegments[len(targetSegments)-1]
	commonDepth := a.findCommonStackDepth(targetContainer)

	b.WriteString(a.closeDownTo(commonDepth))
	b.WriteString(a.openDownTo(targetContainer, leafSegment))
	b.WriteString(a.emitLeaf(leafSegment, arg, valueJSON))
	return b.String()
}

func (a *geminiJSONAccumulator) emitContainer(targetSegments []any, isArray bool) string {
	var b strings.Builder
	b.WriteString(a.closeOpenString())
	b.WriteString(a.ensureRoot())

	commonDepth := a.findCommonStackDepth(targetSegments)
	b.WriteString(a.closeDownTo(commonDepth))
	var leaf any = ""
	if isArray {
		leaf = 0
	}
	b.WriteString(a.openDownTo(targetSegments, leaf))
	return b.String()
}

func (a *geminiJSONAccumulator) findCommonStackDepth(targetContainer []any) int {
	maxDepth := len(a.pathStack) - 1
	if len(targetContainer) < maxDepth {
		maxDepth = len(targetContainer)
	}
	common := 0
	for i := 0; i < maxDepth; i++ {
		if a.pathStack[i+1].segment == targetContainer[i] {
			common++
		} else {
			break
		}
	}
	return common + 1
}

func (a *geminiJSONAccumulator) closeDownTo(targetDepth int) string {
	var b strings.Builder
	for len(a.pathStack) > targetDepth {
		entry := a.pathStack[len(a.pathStack)-1]
		a.pathStack = a.pathStack[:len(a.pathStack)-1]
		if entry.isArray {
			b.WriteByte(']')
		} else {
			b.WriteByte('}')
		}
	}
	return b.String()
}

func (a *geminiJSONAccumulator) openDownTo(targetContainer []any, leafSegment any) string {
	var b strings.Builder
	startIdx := len(a.pathStack) - 1
	for i := startIdx; i < len(targetContainer); i++ {
		pathSegment := targetContainer[i]
		parent := &a.pathStack[len(a.pathStack)-1]
		if parent.childCount > 0 {
			b.WriteByte(',')
		}
		parent.childCount++

		if s, ok := pathSegment.(string); ok {
			b.WriteString(jsonQuoteString(s))
			b.WriteByte(':')
		}

		childSeg := leafSegment
		if i+1 < len(targetContainer) {
			childSeg = targetContainer[i+1]
		}
		_, isArray := childSeg.(int)
		if isArray {
			b.WriteByte('[')
		} else {
			b.WriteByte('{')
		}
		a.pathStack = append(a.pathStack, geminiPartialStackEntry{segment: pathSegment, isArray: isArray, childCount: 0})
	}
	return b.String()
}

func (a *geminiJSONAccumulator) emitLeaf(leafSegment any, arg wirePartialArg, valueJSON string) string {
	var b strings.Builder
	container := &a.pathStack[len(a.pathStack)-1]
	if container.childCount > 0 {
		b.WriteByte(',')
	}
	container.childCount++

	if s, ok := leafSegment.(string); ok {
		b.WriteString(jsonQuoteString(s))
		b.WriteByte(':')
	}

	if arg.StringValue != nil && arg.WillContinue != nil && *arg.WillContinue {
		b.WriteString(valueJSON[:len(valueJSON)-1])
		a.stringOpen = true
	} else {
		b.WriteString(valueJSON)
	}
	return b.String()
}

func parseGeminiJSONPath(rawPath string) []any {
	var segments []any
	for _, part := range strings.Split(rawPath, ".") {
		bracketIdx := strings.IndexByte(part, '[')
		if bracketIdx == -1 {
			segments = append(segments, part)
			continue
		}
		if bracketIdx > 0 {
			segments = append(segments, part[:bracketIdx])
		}
		rest := part[bracketIdx:]
		for {
			open := strings.IndexByte(rest, '[')
			if open == -1 {
				break
			}
			closeIdx := strings.IndexByte(rest[open:], ']')
			if closeIdx == -1 {
				break
			}
			numStr := rest[open+1 : open+closeIdx]
			idx, err := strconv.Atoi(numStr)
			if err == nil && idx >= 0 {
				segments = append(segments, idx)
			}
			rest = rest[open+closeIdx+1:]
		}
	}
	return segments
}

func getGeminiNestedValue(root any, segments []any) (any, bool) {
	cur := root
	for _, seg := range segments {
		switch node := cur.(type) {
		case map[string]any:
			key, ok := geminiSegmentKey(seg)
			if !ok {
				return nil, false
			}
			v, exists := node[key]
			if !exists {
				return nil, false
			}
			cur = v
		case []any:
			idx, ok := seg.(int)
			if !ok || idx < 0 || idx >= len(node) {
				return nil, false
			}
			cur = node[idx]
		default:
			return nil, false
		}
	}
	return cur, true
}

func geminiSegmentKey(seg any) (string, bool) {
	if s, ok := seg.(string); ok {
		return s, true
	}
	if i, ok := seg.(int); ok {
		return strconv.Itoa(i), true
	}
	return "", false
}

func setGeminiPath(node any, segments []any, val any) any {
	if len(segments) == 0 {
		return val
	}
	if idx, ok := segments[0].(int); ok {
		arr, _ := node.([]any)
		for len(arr) <= idx {
			arr = append(arr, nil)
		}
		arr[idx] = setGeminiPath(arr[idx], segments[1:], val)
		return arr
	}
	key, ok := geminiSegmentKey(segments[0])
	if !ok {
		return node
	}
	m, _ := node.(map[string]any)
	if m == nil {
		m = map[string]any{}
	}
	m[key] = setGeminiPath(m[key], segments[1:], val)
	return m
}

// normalizeAndCheckGeminiIndexes 与 Vercel 一致：只放行已有元素或紧邻下一个下标
// （idx <= len），拒绝稀疏数组空洞导致海量 null 填充与输出文本/结构错位。
func normalizeAndCheckGeminiIndexes(root map[string]any, segments []any) bool {
	var cur any = root
	for i := 0; i < len(segments); i++ {
		seg := segments[i]
		if _, isArr := cur.([]any); isArr {
			if s, ok := seg.(string); ok {
				idx, err := strconv.Atoi(s)
				if err == nil && idx >= 0 && int64(idx) < 4294967295 && strconv.Itoa(idx) == s {
					segments[i] = idx
					seg = idx
				}
			}
		}
		if idx, ok := seg.(int); ok {
			length := -1
			if arr, ok := cur.([]any); ok {
				length = len(arr)
			} else if cur == nil {
				length = 0
			}
			if length >= 0 && idx > length {
				return false
			}
		}
		switch node := cur.(type) {
		case map[string]any:
			key, ok := geminiSegmentKey(seg)
			if ok {
				cur = node[key]
			} else {
				cur = nil
			}
		case []any:
			if idx, ok := seg.(int); ok && idx >= 0 && idx < len(node) {
				cur = node[idx]
			} else {
				cur = nil
			}
		default:
			cur = nil
		}
	}
	return true
}

func resolvePartialArgValue(arg wirePartialArg) (val any, valueJSON string, ok bool) {
	switch {
	case arg.StringValue != nil:
		return *arg.StringValue, jsonQuoteString(*arg.StringValue), true
	case arg.NumberValue != nil:
		b, _ := json.Marshal(*arg.NumberValue)
		return *arg.NumberValue, string(b), true
	case arg.BoolValue != nil:
		b, _ := json.Marshal(*arg.BoolValue)
		return *arg.BoolValue, string(b), true
	case arg.hasNull:
		return nil, "null", true
	default:
		return nil, "", false
	}
}
