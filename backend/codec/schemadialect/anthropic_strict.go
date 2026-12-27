package schemadialect

import (
	"bytes"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
)

// Anthropic 结构化输出 / strict 工具的语法编译预算（R7-B2），来源 LiteLLM
// anthropic/chat/transformation.py 的 NATIVE_OUTPUT_* 与 STRICT_TOOLS_MAX_PER_REQUEST。
const (
	AnthropicMaxStrictTools     = 20
	AnthropicMaxOptionalParams  = 24
	AnthropicMaxUnionParams     = 16
	AnthropicMaxGrammarBranches = 2048
)

// AnthropicGrammarMetrics 记录一套 schema 在 Anthropic 语法编译中占用的维度。
type AnthropicGrammarMetrics struct {
	Optional int
	Union    int
	Branches int
}

type anthropicSanitizeState struct {
	relaxedReasons []string
	rewriteReasons []string
	relaxSeen      map[string]bool
	rewriteSeen    map[string]bool
	relaxed        bool
}

// AnthropicSanitizeResult 是 SanitizeAnthropicSchema 的结果。
type AnthropicSanitizeResult struct {
	Out            []byte
	Changed        bool
	Relaxed        bool
	RelaxReasons   []string
	RewriteReasons []string
	Metrics        AnthropicGrammarMetrics
}

// Anthropic 语法编译支持的字符串 format 白名单（官方 SDK SupportedStringFormats）。
var anthropicAllowedFormats = map[string]bool{
	"date-time": true, "time": true, "date": true, "duration": true,
	"email": true, "hostname": true, "uri": true, "ipv4": true, "ipv6": true, "uuid": true,
}

// 不支持由 Anthropic 受限解码语法直接编译、须移入 description 的约束及定序说明文案。
// 顺序固定，保证序列化结果跨进程确定、不打碎提示缓存。
var anthropicConstraintLabels = [][2]string{
	{"minItems", "minimum number of items: {}"},
	{"maxItems", "maximum number of items: {}"},
	{"uniqueItems", "all array items must be unique"},
	{"contains", "array must contain an item matching: {}"},
	{"minContains", "minimum number of matching items: {}"},
	{"maxContains", "maximum number of matching items: {}"},
	{"prefixItems", "leading items must match, in order: {}"},
	{"minimum", "minimum value: {}"},
	{"maximum", "maximum value: {}"},
	{"exclusiveMinimum", "exclusive minimum value: {}"},
	{"exclusiveMaximum", "exclusive maximum value: {}"},
	{"multipleOf", "must be a multiple of {}"},
	{"minLength", "minimum length: {}"},
	{"maxLength", "maximum length: {}"},
	{"minProperties", "minimum number of properties: {}"},
	{"maxProperties", "maximum number of properties: {}"},
	{"patternProperties", "properties whose names match each pattern must satisfy: {}"},
	{"propertyNames", "property names must satisfy: {}"},
	{"dependentRequired", "dependent required properties: {}"},
	{"dependentSchemas", "dependent schemas: {}"},
	{"unevaluatedProperties", "unevaluated properties must satisfy: {}"},
	{"if", "conditional (if): {}"},
	{"then", "conditional (then): {}"},
	{"else", "conditional (else): {}"},
	{"not", "must not match: {}"},
}

var anthropicPositionalKeywords = map[string]bool{
	"example": true, "ge": true, "gt": true, "le": true, "lt": true,
	"multiple_of": true, "max_digits": true, "decimal_places": true,
}

var anthropicMapKeywords = map[string]bool{
	"$defs": true, "definitions": true, "dependentSchemas": true, "patternProperties": true, "properties": true,
}

var anthropicListKeywords = map[string]bool{
	"allOf": true, "anyOf": true, "oneOf": true, "prefixItems": true,
}

var anthropicSingleKeywords = map[string]bool{
	"additionalItems": true, "additionalProperties": true, "contains": true, "else": true, "if": true,
	"items": true, "not": true, "propertyNames": true, "then": true, "unevaluatedItems": true, "unevaluatedProperties": true,
}

// SanitizeAnthropicSchema 把 schema 清洗成 Anthropic 受限解码语法可编译的形态
// （R7-B2，对齐 Anthropic 官方 SDK transform_schema 与 LiteLLM
// filter_anthropic_output_schema / native_output_schema）：
//   - oneOf → anyOf（两者并存时合并分支）；
//   - type=object 强制 additionalProperties:false；
//   - 语法不支持的约束从 schema 剔除并按固定键序追加进 description（minItems 0/1 保留）；
//   - 非白名单字符串 format 与含 lookaround 的 pattern 移入 description；enum 与声明 type 冲突时删 type；
//   - 保留 $defs / definitions / $ref 并递归清洗（$ref 缺 # 前缀的片段补 #）；
//   - 含 $ref 的节点只保留 $ref、非空 $defs/definitions 与 description（兄弟约束键剔除并说明）。
func SanitizeAnthropicSchema(raw []byte) AnthropicSanitizeResult {
	res := AnthropicSanitizeResult{Out: raw}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var root any
	if err := dec.Decode(&root); err != nil {
		return res
	}
	st := &anthropicSanitizeState{relaxSeen: map[string]bool{}, rewriteSeen: map[string]bool{}}
	cleaned := st.walk(root, 0)
	out, err := json.Marshal(cleaned)
	if err != nil {
		return res
	}
	// 语义未变且 JSON 规范化前后等价时仍用规范化结果无妨；仅当字节不同才报 Changed。
	// Changed 以实际输出字节为准（排除纯空白差异）：即使只补了 additionalProperties:false
	// 而无损注记不需要报，编码器也必须拿到真正写进 schema 的 false。
	compactRaw := &bytes.Buffer{}
	if cerr := json.Compact(compactRaw, bytes.TrimSpace(raw)); cerr == nil && bytes.Equal(compactRaw.Bytes(), out) {
		res.Metrics = anthropicMetricsOfNode(cleaned)
		return res
	}
	res.Changed = true
	res.Out = out
	res.Relaxed = st.relaxed
	res.RelaxReasons = st.relaxedReasons
	res.RewriteReasons = st.rewriteReasons
	res.Metrics = anthropicMetricsOfNode(cleaned)
	return res
}

func (st *anthropicSanitizeState) markRelax(reason string) {
	st.relaxed = true
	if !st.relaxSeen[reason] {
		st.relaxSeen[reason] = true
		st.relaxedReasons = append(st.relaxedReasons, reason)
	}
}

func (st *anthropicSanitizeState) markRewrite(reason string) {
	if !st.rewriteSeen[reason] {
		st.rewriteSeen[reason] = true
		st.rewriteReasons = append(st.rewriteReasons, reason)
	}
}

func (st *anthropicSanitizeState) walk(node any, depth int) any {
	if depth > 64 {
		return node
	}
	m, ok := node.(map[string]any)
	if !ok {
		return node
	}
	out := make(map[string]any, len(m)+1)

	// $ref 节点收敛（R7-A3 Anthropic 半边）：Anthropic 受限文法与官方 SDK
	// transform_schema 一样只把 $ref 节点当引用处理，兄弟约束键（minLength、
	// type、anyOf、pattern 等）轻则忽略重则拒收。只保留规范化后的 $ref、递归
	// 清洗后的定义表（根 {"$ref":"#/$defs/Node","$defs":{...}} 形态不能丢 $defs）
	// 与 description（追加被删兄弟键清单的定序提示）。
	if ref, ok := m["$ref"].(string); ok && ref != "" {
		normRef := anthropicNormRef(ref)
		if normRef != ref {
			st.markRewrite("normalized relative $ref fragment with leading #")
		}
		refOut := map[string]any{"$ref": normRef}
		dropped := make([]string, 0)
		for k := range m {
			switch k {
			case "$ref", "$defs", "definitions", "description":
				continue
			default:
				dropped = append(dropped, k)
			}
		}
		sort.Strings(dropped)
		for _, dk := range []string{"$defs", "definitions"} {
			if dm, ok := m[dk].(map[string]any); ok && len(dm) > 0 {
				refOut[dk] = st.walkMapValues(dm, depth+1)
			}
		}
		desc, _ := m["description"].(string)
		if len(dropped) > 0 {
			note := "Note: sibling keywords alongside $ref are not compiled by Anthropic grammar and were removed: " + strings.Join(dropped, ", ") + "."
			if desc != "" {
				desc = desc + " " + note
			} else {
				desc = note
			}
			st.markRelax("removed sibling keywords alongside $ref: " + strings.Join(dropped, ", "))
		}
		if desc != "" {
			refOut["description"] = desc
		} else if _, hasDesc := m["description"]; hasDesc {
			refOut["description"] = ""
		}
		return refOut
	}

	// 1) 定序收集要移入 description 的约束。
	unsupported := map[string]bool{}
	for _, pair := range anthropicConstraintLabels {
		unsupported[pair[0]] = true
	}
	if minItems, has := m["minItems"]; has && anthropicMinItemsEnforceable(minItems) {
		delete(unsupported, "minItems")
	}
	notes := make([]string, 0)
	removedKeys := make([]string, 0)
	for _, pair := range anthropicConstraintLabels {
		k, label := pair[0], pair[1]
		v, present := m[k]
		if !present || !unsupported[k] {
			continue
		}
		removedKeys = append(removedKeys, k)
		// uniqueItems:false 之类的假布尔不构成约束，不追加误导性说明。
		if b, isB := v.(bool); isB && !b {
			continue
		}
		var valStr string
		switch v.(type) {
		case map[string]any, []any:
			if b, err := json.Marshal(v); err == nil {
				valStr = string(b)
			}
		case json.Number:
			valStr = v.(json.Number).String()
		default:
			valStr = strings.TrimSpace(strings.ReplaceAll(strings.TrimSpace(jsonCompactString(v)), "\n", " "))
		}
		notes = append(notes, strings.Replace(label, "{}", valStr, 1))
	}
	if len(removedKeys) > 0 {
		st.markRelax("unsupported grammar keywords moved to description: " + strings.Join(removedKeys, ", "))
	}

	// 官方 schema-rules「Nonstandard keywords」：nullable 与 x- 自定义键在 >5.5 模型直接 400；
	// example / ge / multiple_of 等 Pydantic 别名只在 object 节点或紧邻 anyOf 时 400。
	// 统一移入 description（与官方 transform_schema 一致），不删标准元数据 title/const/examples。
	extraRemoved := map[string]bool{}
	mkeys := make([]string, 0, len(m))
	for k := range m {
		mkeys = append(mkeys, k)
	}
	sort.Strings(mkeys)
	positionalApplies := anthropicIsObjectNode(m) || m["properties"] != nil || m["anyOf"] != nil || m["oneOf"] != nil
	extraKeys := make([]string, 0)
	for _, k := range mkeys {
		if k == "nullable" || strings.HasPrefix(k, "x-") {
			extraRemoved[k] = true
			extraKeys = append(extraKeys, k)
			notes = append(notes, "nonstandard keyword "+k+": "+strings.TrimSpace(jsonCompactString(m[k])))
		} else if anthropicPositionalKeywords[k] && positionalApplies {
			extraRemoved[k] = true
			extraKeys = append(extraKeys, k)
			notes = append(notes, "keyword "+k+" not accepted on object/anyOf moved to description: "+strings.TrimSpace(jsonCompactString(m[k])))
		}
	}
	if len(extraKeys) > 0 {
		st.markRelax("nonstandard or position-invalid keywords moved to description: " + strings.Join(extraKeys, ", "))
	}

	// 2) 字符串 format 白名单：不在白名单的移入 description 附加说明。
	formatRemoved := false
	if fv, has := m["format"].(string); has && !anthropicAllowedFormats[fv] {
		notes = append(notes, "format: "+fv)
		formatRemoved = true
		st.markRelax("string format " + strconv.Quote(fv) + " outside Anthropic grammar whitelist moved to description")
	}

	// 2b) lookaround / 词边界 / 反向引用 pattern：Anthropic 受限文法不支持前瞻后顾断言，
	// 官方正则规则同样不支持 \b/\B 与 \1-\9；output_config.format 无 strict 开关，移入 description。
	patternRemoved := false
	if pv, has := m["pattern"].(string); has && anthropicHasLookaround(pv) {
		notes = append(notes, "pattern with lookaround assertion: "+pv)
		patternRemoved = true
		st.markRelax("lookaround pattern moved to description (Anthropic grammar does not compile lookaround assertions)")
	} else if pv, has := m["pattern"].(string); has && anthropicHasBackrefOrWordBoundary(pv) {
		notes = append(notes, "pattern with backreference or word boundary: "+pv)
		patternRemoved = true
		st.markRelax("regex pattern with unsupported backreference or word boundary moved to description")
	}

	// 3) enum 与声明 type 冲突时删 type。
	dropsType := anthropicEnumTypeConflict(m)
	if dropsType {
		st.markRelax("declared type conflicts with enum values and was removed")
	}

	// 4) 组装基础键（保持原键值，剔除已处理项后递归）。
	for k, v := range m {
		if unsupported[k] || extraRemoved[k] || (k == "type" && dropsType) || (k == "format" && formatRemoved) ||
			(k == "pattern" && patternRemoved) || k == "description" || k == "oneOf" || k == "anyOf" {
			continue
		}
		switch k {
		case "properties", "$defs", "definitions":
			out[k] = st.walkMapValues(v, depth+1)
		case "items":
			out[k] = st.walk(v, depth+1)
		case "allOf":
			if arr, ok := v.([]any); ok {
				out[k] = st.walkList(arr, depth+1)
			} else {
				out[k] = v
			}
		case "$ref":
			if ref, ok := v.(string); ok {
				if strings.HasPrefix(ref, "/$defs/") || strings.HasPrefix(ref, "/definitions/") {
					out[k] = "#" + ref
					st.markRewrite("normalized relative $ref fragment with leading #")
				} else {
					out[k] = v
				}
			} else {
				out[k] = v
			}
		default:
			out[k] = v
		}
	}

	// 5) description（原描述 + Note 附加段）。
	origDesc, _ := m["description"].(string)
	newDesc := origDesc
	if len(notes) > 0 {
		noteText := "Note: " + strings.Join(notes, ", ") + "."
		if origDesc != "" {
			newDesc = origDesc + " " + noteText
		} else {
			newDesc = noteText
		}
	}
	if _, has := m["description"]; has || newDesc != "" {
		out["description"] = newDesc
	}

	// 6) anyOf / oneOf 合并为 anyOf。
	var branches []any
	if arr, ok := m["anyOf"].([]any); ok {
		branches = append(branches, st.walkList(arr, depth+1)...)
	}
	if arr, ok := m["oneOf"].([]any); ok {
		branches = append(branches, st.walkList(arr, depth+1)...)
		st.markRewrite("oneOf converted to anyOf for Anthropic grammar")
	}
	if len(branches) > 0 {
		out["anyOf"] = branches
	} else if _, hadAny := m["anyOf"].([]any); hadAny {
		out["anyOf"] = []any{}
	}

	// 7) 对象强制 additionalProperties:false。
	if anthropicIsObjectNode(out) {
		if ap, exists := out["additionalProperties"]; !exists {
			// 官方 SDK transform_schema 无条件补 additionalProperties:false（strict 语法的固有形态），不报有损。
			out["additionalProperties"] = false
		} else if b, isB := ap.(bool); !(isB && !b) {
			out["additionalProperties"] = false
			st.markRelax("object schema additionalProperties narrowed to false")
		}
	}
	return out
}

func (st *anthropicSanitizeState) walkMapValues(v any, depth int) any {
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}
	out := make(map[string]any, len(m))
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out[k] = st.walk(m[k], depth+1)
	}
	return out
}

func (st *anthropicSanitizeState) walkList(arr []any, depth int) []any {
	out := make([]any, len(arr))
	for i, item := range arr {
		out[i] = st.walk(item, depth+1)
	}
	return out
}

func jsonCompactString(v any) string {
	if b, err := json.Marshal(v); err == nil {
		return string(b)
	}
	s, _ := v.(string)
	return s
}

func anthropicMinItemsEnforceable(v any) bool {
	switch n := v.(type) {
	case json.Number:
		return n.String() == "0" || n.String() == "1"
	case float64:
		return n == 0 || n == 1
	case int:
		return n == 0 || n == 1
	}
	return false
}

func anthropicEnumMatchesType(t string, v any) bool {
	switch t {
	case "null":
		return v == nil
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "integer":
		n, ok := v.(json.Number)
		if !ok {
			_, isF := v.(float64)
			return isF
		}
		_, err := n.Int64()
		return err == nil
	case "number":
		_, ok := v.(json.Number)
		if !ok {
			_, isF := v.(float64)
			return isF
		}
		return true
	case "string":
		_, ok := v.(string)
		return ok
	case "array":
		_, ok := v.([]any)
		return ok
	case "object":
		_, ok := v.(map[string]any)
		return ok
	}
	return true
}

func anthropicEnumTypeConflict(m map[string]any) bool {
	enumVals, ok := m["enum"].([]any)
	if !ok {
		return false
	}
	tv, has := m["type"]
	if !has || tv == nil {
		return false
	}
	if tl, isL := tv.([]any); isL && len(tl) > 0 {
		return true
	}
	t, ok := tv.(string)
	if !ok {
		return false
	}
	for _, ev := range enumVals {
		if !anthropicEnumMatchesType(t, ev) {
			return true
		}
	}
	return false
}

func anthropicIsObjectNode(m map[string]any) bool {
	tv, ok := m["type"]
	if !ok {
		return false
	}
	if t, ok := tv.(string); ok {
		return t == "object"
	}
	if tl, ok := tv.([]any); ok {
		for _, item := range tl {
			if s, ok := item.(string); ok && s == "object" {
				return true
			}
		}
	}
	return false
}

// AnthropicStrictUnfitReason 检查 schema（清洗前）是否会导致 Anthropic strict 语法
// 编译失败（开放 map、不可解析或循环 $ref、lookaround 正则、白名单外字符串 format、
// 单 schema 超预算）。返回空串表示可编译。
func AnthropicStrictUnfitReason(raw []byte) string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var root any
	if err := dec.Decode(&root); err != nil {
		return "schema is not valid JSON"
	}
	rootMap, ok := root.(map[string]any)
	if !ok {
		return "schema root is not a JSON object"
	}
	nodes := anthropicSchemaNodes(rootMap)
	for _, n := range nodes {
		if anthropicIsOpenObject(n) {
			return "explicitly open object (additionalProperties:true/schema or patternProperties) is not compilable in Anthropic strict grammar without narrowing"
		}
		if pat, ok := n["pattern"].(string); ok && anthropicHasLookaround(pat) {
			return "lookaround regex pattern is not compilable in Anthropic strict grammar"
		}
		if fv, ok := n["format"].(string); ok && anthropicMayBeString(n) && !anthropicAllowedFormats[fv] {
			return "string format " + strconv.Quote(fv) + " is outside Anthropic grammar whitelist"
		}
		if (n["anyOf"] != nil || n["oneOf"] != nil) && (n["type"] != nil || n["properties"] != nil) {
			return "anyOf/oneOf alongside sibling type or properties is rejected by Anthropic grammar (400)"
		}
		if arr, ok := n["allOf"].([]any); ok && len(arr) >= 2 {
			types := map[string]bool{}
			for _, item := range arr {
				bm, ok := item.(map[string]any)
				if !ok {
					continue
				}
				for _, rk := range []string{"$ref", "anyOf", "allOf"} {
					if _, has := bm[rk]; has {
						return "allOf with two or more schemas where one directly contains " + rk + " is rejected by Anthropic grammar (400)"
					}
				}
				if ts, ok := bm["type"].(string); ok && ts != "" {
					types[ts] = true
				}
			}
			if len(types) > 1 {
				return "allOf with conflicting scalar type values across branches is rejected by Anthropic grammar (400)"
			}
		}
		if ev, ok := n["enum"].([]any); ok {
			for _, v := range ev {
				switch v.(type) {
				case map[string]any, []any:
					return "complex object/array values inside enum are rejected by Anthropic grammar (400)"
				}
			}
		}
	}
	if anthropicHasBadRefs(rootMap) {
		return "schema contains unresolvable, external, or cyclic $ref references"
	}
	m := anthropicMetricsOfNodes(nodes)
	if m.Optional > AnthropicMaxOptionalParams || m.Union > AnthropicMaxUnionParams || m.Branches > AnthropicMaxGrammarBranches {
		return "schema exceeds Anthropic per-schema grammar budget"
	}
	return ""
}

func anthropicMayBeString(n map[string]any) bool {
	tv, ok := n["type"]
	if !ok {
		return true
	}
	if t, ok := tv.(string); ok {
		return t == "string"
	}
	if tl, ok := tv.([]any); ok {
		for _, item := range tl {
			if s, ok := item.(string); ok && s == "string" {
				return true
			}
		}
	}
	return false
}

func anthropicHasLookaround(pat string) bool {
	return strings.Contains(pat, "(?=") || strings.Contains(pat, "(?!") ||
		strings.Contains(pat, "(?<=") || strings.Contains(pat, "(?<!")
}

// anthropicHasBackrefOrWordBoundary 检测正则里的 \b/\B 词边界或 \1-\9 反向引用；
// 双反斜杠转义字面量（如 \\b）跳过转义对，不误判。
func anthropicHasBackrefOrWordBoundary(pat string) bool {
	for i := 0; i+1 < len(pat); i++ {
		if pat[i] != '\\' {
			continue
		}
		c := pat[i+1]
		if c == 'b' || c == 'B' || (c >= '1' && c <= '9') {
			return true
		}
		i++
	}
	return false
}

func anthropicIsOpenObject(n map[string]any) bool {
	// 省略 additionalProperties（含无参工具的 {"type":"object"}）不算开放 map：
	// 清洗器会按官方 SDK 口径补成 false。只有显式声明开放或 schema 化的
	// additionalProperties 或 patternProperties 才无法在不丢语义的前提下闭合。
	if ap, ok := n["additionalProperties"]; ok {
		if b, isB := ap.(bool); isB && b {
			return true
		}
		if _, isM := ap.(map[string]any); isM {
			return true
		}
	}
	if _, hasPP := n["patternProperties"]; hasPP {
		return true
	}
	return false
}

// AnthropicSchemaMetricsOf 返回给定原始 schema 的语法预算指标（解析失败返回零值）。
func AnthropicSchemaMetricsOf(raw []byte) AnthropicGrammarMetrics {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var root any
	if err := dec.Decode(&root); err != nil {
		return AnthropicGrammarMetrics{}
	}
	return anthropicMetricsOfNode(root)
}

func anthropicMetricsOfNode(root any) AnthropicGrammarMetrics {
	rootMap, ok := root.(map[string]any)
	if !ok {
		return AnthropicGrammarMetrics{}
	}
	return anthropicMetricsOfNodes(anthropicSchemaNodes(rootMap))
}

func anthropicMetricsOfNodes(nodes []map[string]any) AnthropicGrammarMetrics {
	m := AnthropicGrammarMetrics{}
	for _, n := range nodes {
		props, _ := n["properties"].(map[string]any)
		req := map[string]bool{}
		if r, ok := n["required"].([]any); ok {
			for _, item := range r {
				if s, ok := item.(string); ok {
					req[s] = true
				}
			}
		}
		opt := 0
		for k := range props {
			if !req[k] {
				opt++
			}
		}
		m.Optional += opt
		if len(props) > 0 {
			m.Branches += (1 << uint(opt)) * (len(props) - opt + 1)
		}
		for _, pv := range props {
			if pm, ok := pv.(map[string]any); ok && anthropicIsUnionNode(pm) {
				m.Union++
			}
		}
	}
	return m
}

func anthropicIsUnionNode(n map[string]any) bool {
	if _, ok := n["anyOf"].([]any); ok {
		return true
	}
	if _, ok := n["oneOf"].([]any); ok {
		return true
	}
	if tl, ok := n["type"].([]any); ok && len(tl) > 1 {
		return true
	}
	return false
}

// anthropicSchemaNodes 只遍历 schema 关键字位置（不进入 default/const/enum 等数据值）。
func anthropicSchemaNodes(root map[string]any) []map[string]any {
	var out []map[string]any
	stack := []any{root}
	for len(stack) > 0 {
		v := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		m, ok := v.(map[string]any)
		if !ok {
			continue
		}
		out = append(out, m)
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			val := m[k]
			switch {
			case anthropicMapKeywords[k]:
				if sub, ok := val.(map[string]any); ok {
					subKeys := make([]string, 0, len(sub))
					for sk := range sub {
						subKeys = append(subKeys, sk)
					}
					sort.Strings(subKeys)
					for _, sk := range subKeys {
						if sm, ok := sub[sk].(map[string]any); ok {
							stack = append(stack, sm)
						}
					}
				}
			case anthropicListKeywords[k]:
				if arr, ok := val.([]any); ok {
					for i := len(arr) - 1; i >= 0; i-- {
						if sm, ok := arr[i].(map[string]any); ok {
							stack = append(stack, sm)
						}
					}
				}
			case anthropicSingleKeywords[k]:
				if sm, ok := val.(map[string]any); ok {
					stack = append(stack, sm)
				}
			}
		}
	}
	return out
}

func anthropicNormRef(ref string) string {
	if strings.HasPrefix(ref, "/$defs/") || strings.HasPrefix(ref, "/definitions/") {
		return "#" + ref
	}
	return ref
}

func anthropicHasBadRefs(root map[string]any) bool {
	defs := map[string]map[string]any{}
	for _, dk := range []string{"$defs", "definitions"} {
		if dm, ok := root[dk].(map[string]any); ok {
			keys := make([]string, 0, len(dm))
			for k := range dm {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				if body, ok := dm[k].(map[string]any); ok {
					defs["#/"+dk+"/"+k] = body
				}
			}
		}
	}
	refsOf := func(m map[string]any) []string {
		seen := map[string]bool{}
		for _, n := range anthropicSchemaNodes(m) {
			if r, ok := n["$ref"].(string); ok {
				seen[anthropicNormRef(r)] = true
			}
		}
		out := make([]string, 0, len(seen))
		for r := range seen {
			out = append(out, r)
		}
		return out
	}
	for _, r := range refsOf(root) {
		if _, ok := defs[r]; !ok {
			return true
		}
	}
	// DFS 检测所有定义内部的循环引用。
	const (
		white = 0
		gray  = 1
		black = 2
	)
	color := map[string]int{}
	var visit func(string) bool
	visit = func(name string) bool {
		color[name] = gray
		for _, r := range refsOf(defs[name]) {
			if _, ok := defs[r]; !ok {
				return false
			}
			if color[r] == gray {
				return false
			}
			if color[r] == white && !visit(r) {
				return false
			}
		}
		color[name] = black
		return true
	}
	for k := range defs {
		if color[k] == white && !visit(k) {
			return true
		}
	}
	return false
}
