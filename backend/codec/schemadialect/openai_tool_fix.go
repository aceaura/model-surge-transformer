package schemadialect

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// OpenAIToolFixResult 是 SanitizeOpenAIToolSchema 的结果。
type OpenAIToolFixResult struct {
	Out     []byte
	Changed bool
	// DroppedRegex 是被删除的 pattern 值与 patternProperties 键的个数。
	DroppedRegex int
	// WidenedAddProps 表示原本 additionalProperties:false 的对象因被删
	// patternProperties 键做了补偿（放宽为被删键子 schema 的 anyOf 或单个 schema），
	// 以保留「这些键名仍允许存在」的语义（LiteLLM 同规则）。
	WidenedAddProps bool
	// DroppedBoolExclusive 表示删除了没有 minimum/maximum 可折算的布尔
	// exclusiveMinimum:true / exclusiveMaximum:true 关键字（OpenAPI 3.0 布尔形态
	// 直接发给 JSON Schema 2020-12 数值型校验器必 400）。
	DroppedBoolExclusive bool
	// Truncated 表示深度或节点预算耗尽，更深处子树未继续清洗。
	Truncated bool
}

const (
	openAIToolFixMaxDepth = 32
	openAIToolFixMaxNodes = 4096
)

// SanitizeOpenAIToolSchema 清洗发往 OpenAI Chat/Responses 的工具参数 schema。
//
// 依据（LiteLLM drop_non_python_regex_patterns / drop_lookaround_regex_patterns）：
// OpenAI 会用 jsonschema format checker 把每个 pattern 与每个 patternProperties 键
// 交给 Python re.compile——ECMA 的 Unicode 属性转义 \p{...}/\P{...} 以及 JS 命名捕获组
// (?<name>...) 在 Python re 里直接报 "'...' is not a 'regex'"，整条工具请求被 400 拒收，
// 与 strict 开关无关。OpenAI 严格模式文法编译同样拒收 lookaround ((?= (?! (?<= (?<!)。
//
// 纪律：
//   - 只在 schema 位置下钻，default/const/enum/examples/description 里的同名键是数据，绝不动；
//   - 不进入 not / if / then / else / dependentSchemas：在否定或条件分支里删约束
//     可能让 not:{pattern:...} 退化成 not:{}（恒假）造成极性反转；
//   - OpenAPI 布尔 exclusiveMinimum/exclusiveMaximum 折算为数值形态（同树同一位置规则）。
func SanitizeOpenAIToolSchema(raw []byte) (OpenAIToolFixResult, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var root map[string]any
	if err := dec.Decode(&root); err != nil || root == nil {
		if err == nil {
			err = fmt.Errorf("tool schema root must be a JSON object")
		}
		return OpenAIToolFixResult{Out: raw}, err
	}
	st := &openAIToolFixState{nodes: openAIToolFixMaxNodes}
	sanitizeOpenAIToolNode(root, 0, st)
	if !st.changed {
		return OpenAIToolFixResult{Out: raw}, nil
	}
	b, err := json.Marshal(root)
	if err != nil {
		return OpenAIToolFixResult{Out: raw}, err
	}
	return OpenAIToolFixResult{
		Out:                  b,
		Changed:              true,
		DroppedRegex:         st.droppedRegex,
		WidenedAddProps:      st.widenedAddProps,
		DroppedBoolExclusive: st.droppedBoolExclusive,
		Truncated:            st.truncated,
	}, nil
}

type openAIToolFixState struct {
	nodes                int
	changed              bool
	droppedRegex         int
	widenedAddProps      bool
	droppedBoolExclusive bool
	truncated            bool
}

func sanitizeOpenAIToolNode(obj map[string]any, depth int, st *openAIToolFixState) {
	if depth > openAIToolFixMaxDepth || st.nodes <= 0 {
		st.truncated = true
		return
	}
	st.nodes--

	// 1) OpenAPI 3.0 布尔 exclusiveMinimum / exclusiveMaximum 折算为数值型。
	foldBoolExclusive(obj, "exclusiveMinimum", "minimum", st)
	foldBoolExclusive(obj, "exclusiveMaximum", "maximum", st)

	// 2) 顶层 pattern 字符串。
	if p, ok := obj["pattern"].(string); ok && isOpenAIRejectedRegex(p) {
		delete(obj, "pattern")
		st.droppedRegex++
		st.changed = true
	}

	// 3) patternProperties：按「键名正则」过滤（键名是正则，properties 的键名不是正则），
	// 未删的子 schema 值继续递归清洗。被删键在 additionalProperties:false 下做补偿。
	if pp, ok := obj["patternProperties"].(map[string]any); ok {
		keys := make([]string, 0, len(pp))
		for k := range pp {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var droppedSubs []any
		for _, k := range keys {
			val := pp[k]
			if isOpenAIRejectedRegex(k) {
				delete(pp, k)
				if vm, isM := val.(map[string]any); isM {
					// 只对保留进补偿的子 schema 递归清洗。
					sanitizeOpenAIToolNode(vm, depth+1, st)
				}
				droppedSubs = append(droppedSubs, val)
				st.droppedRegex++
				st.changed = true
				continue
			}
			if vm, isM := val.(map[string]any); isM {
				sanitizeOpenAIToolNode(vm, depth+1, st)
			}
		}
		if len(pp) == 0 {
			delete(obj, "patternProperties")
		}
		if len(droppedSubs) > 0 {
			if ap, isB := obj["additionalProperties"].(bool); isB && !ap {
				if len(droppedSubs) == 1 {
					obj["additionalProperties"] = droppedSubs[0]
				} else {
					obj["additionalProperties"] = map[string]any{"anyOf": droppedSubs}
				}
				st.widenedAddProps = true
				st.changed = true
			}
		}
	}

	// 4) 只在约束弱化方向安全的位置递归（不进 not / if / then / else / dependentSchemas）。
	for _, k := range []string{
		"additionalItems", "additionalProperties", "contains",
		"propertyNames", "unevaluatedItems", "unevaluatedProperties",
	} {
		if sub, ok := obj[k].(map[string]any); ok {
			sanitizeOpenAIToolNode(sub, depth+1, st)
		}
	}
	if items, ok := obj["items"]; ok {
		switch v := items.(type) {
		case map[string]any:
			sanitizeOpenAIToolNode(v, depth+1, st)
		case []any:
			for _, el := range v {
				if em, isM := el.(map[string]any); isM {
					sanitizeOpenAIToolNode(em, depth+1, st)
				}
			}
		}
	}
	for _, k := range []string{"properties", "$defs", "definitions"} {
		if m, ok := obj[k].(map[string]any); ok {
			for _, v := range m {
				if vm, isM := v.(map[string]any); isM {
					sanitizeOpenAIToolNode(vm, depth+1, st)
				}
			}
		}
	}
	for _, k := range []string{"oneOf", "anyOf", "allOf", "prefixItems"} {
		if arr, ok := obj[k].([]any); ok {
			for _, el := range arr {
				if em, isM := el.(map[string]any); isM {
					sanitizeOpenAIToolNode(em, depth+1, st)
				}
			}
		}
	}
}

func foldBoolExclusive(obj map[string]any, exKey, baseKey string, st *openAIToolFixState) {
	b, ok := obj[exKey].(bool)
	if !ok {
		return
	}
	st.changed = true
	if !b {
		// OpenAPI exclusiveMinimum:false 即普通 inclusive minimum，直接删布尔键。
		delete(obj, exKey)
		return
	}
	if base, exists := obj[baseKey]; exists {
		// minimum:5 + exclusiveMinimum:true（>5）→ exclusiveMinimum:5（数值）。
		obj[exKey] = base
		delete(obj, baseKey)
		return
	}
	// 没有界值数字时无法表达「大于某数」，删掉布尔键避免发出 2020-12 非法类型。
	delete(obj, exKey)
	st.droppedBoolExclusive = true
}

// isOpenAIRejectedRegex 判定 Python re 或 OpenAI 严格文法拒收的 ECMA 正则特征：
//   - \p{...} / \P{...} Unicode 属性转义（Python re 不支持；连续反斜杠转义已排除）；
//   - JS 命名反向引用 \k<name> / \k（Python re 报 bad escape \k）；
//   - lookaround opener：(?= (?! (?<= (?<!;
//   - JS 命名捕获组 (?<name>（Python re 只认 (?P<name>，把 (?<name> 判为非法扩展）；
//   - Python re.compile 直接报 re.error 的语法残缺：未闭合字符集（含 "[]"、"[^]"）、
//     未配对圆括号、末尾孤立反斜杠、未闭合 (?# 注释；
//   - 非作用域行内 flag 组的 Python 非法形态：模式中段全局 flag（如 a(?i)b）、
//     带 - 或 L 或空 flag 的非冒号组（(?-i) / (?i-m) / (?-) / (?L)）。
func isOpenAIRejectedRegex(s string) bool {
	inClass := false
	firstInClass := false
	parenDepth := 0
	atStart := true
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' {
			if i+1 >= len(s) {
				return true // 末尾孤立反斜杠：Python re "bad escape (end of pattern)"
			}
			if s[i+1] == 'p' || s[i+1] == 'P' || s[i+1] == 'k' {
				return true
			}
			if inClass {
				firstInClass = false // 转义占掉了首字符位，如 [\\]] 后续 ] 是闭合括号
			}
			i++ // 跳过被转义的字节，保证 \\p{、\\[ 等字面反斜杠不误判。
			continue
		}
		if inClass {
			if firstInClass && s[i] == '^' {
				continue // [^ 的 ^ 不占首字符位，首位的 ] 仍是字面量
			}
			if s[i] == ']' {
				if firstInClass {
					// [] 或 [^] 中首位的 ] 是字面量，集合尚未闭合。
					firstInClass = false
					continue
				}
				inClass = false
				continue
			}
			firstInClass = false
			continue
		}
		switch s[i] {
		case '[':
			inClass = true
			firstInClass = true
			atStart = false
		case '(':
			if i+1 < len(s) && s[i+1] == '?' {
				if i+2 >= len(s) {
					parenDepth++ // "(?" 本身就是未闭合组
					atStart = false
					continue
				}
				switch s[i+2] {
				case '=', '!', '<':
					// (?<= / (?<! lookbehind，(?<name> JS 命名组，lookahead (?= (?!，均拒。
					return true
				case '#':
					// (?#...) 注释：内容里的括号/方括号不参与配对计数。
					end := strings.IndexByte(s[i+3:], ')')
					if end < 0 {
						return true
					}
					i = i + 3 + end // 停在注释的 ')' 上
					continue        // 注释不改变后续全局 flag 是否仍在模式开头
				}
				j := i + 2
				hasLetter, hasL, hasMinus := false, false, false
				for j < len(s) && strings.IndexByte("aiLmsux-", s[j]) >= 0 {
					switch s[j] {
					case '-':
						hasMinus = true
					case 'L':
						hasL = true
					default:
						hasLetter = true
					}
					j++
				}
				if j < len(s) && s[j] == ')' && j > i+2 {
					// 非冒号的纯 flag 组：Python 只允许出现在模式开头的 (?flags)，
					// 且不含 -、L、空 flag（带 - 的非冒号写法在 Python 必报 missing :）。
					if hasMinus || hasL || !hasLetter || !atStart {
						return true
					}
					i = j // 跳过整组，atStart 保持 true（允许 (?a)(?i) 连续开头 flag 组）
					continue
				}
			}
			parenDepth++
			atStart = false
		case ')':
			parenDepth--
			if parenDepth < 0 {
				return true
			}
			atStart = false
		default:
			atStart = false
		}
	}
	return inClass || parenDepth != 0
}
