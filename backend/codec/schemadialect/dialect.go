// Package schemadialect 把工具的 JSON Schema 改写成目标协议能接受的方言。
//
// 独立成包而非塞进 codec：这是纯粹的 JSON 树变换，与协议注册表、能力位、
// 诊断都无关，混进 codec 会让那个包同时承担四件事。
package schemadialect

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
)

// maxDepth 是下钻深度上限。超限即停止下钻并原样保留该子树。
//
// 真实工具 schema 极少超过 6 层，32 已是两倍以上裕量；设上限是因为
// 病态深度的 schema 会耗尽栈。
const maxDepth = 32

// childKeys 是值本身就是普通子 schema 的键。条件/否定关键字（not/if/then/else）
// 刻意不在此列：在 not 里删 minimum 会放宽被否定条件造成极性反转（not:{} 甚至
// 恒为 false 让字段永不可满足），在 if 里删条件关键字会改变分支选择。
var childKeys = map[string]bool{
	"items":                 true,
	"additionalProperties":  true,
	"contains":              true,
	"propertyNames":         true,
	"unevaluatedItems":      true,
	"unevaluatedProperties": true,
}

// childMapKeys 是值为「名字 → 子 schema」映射的普通键。dependentSchemas 同理
// 属于条件触发约束，不做内部有损弱化。
var childMapKeys = map[string]bool{
	"properties":        true,
	"patternProperties": true,
	"$defs":             true,
	"definitions":       true,
}

// conditionalKeys 只允许「目标方言接受则整棵原样保留」或「目标方言拒绝则由
// 外层白名单整棵删除并记 loss」（F-06a 子项 2），绝不进入子树内部清洗。
var conditionalKeys = map[string]bool{
	"not":              true,
	"if":               true,
	"then":             true,
	"else":             true,
	"dependentSchemas": true,
}

// maxNodes 是单棵 schema 树遍历的节点预算上限（F-06a 子项 3），防止恶意
// 巨型树耗尽 CPU/内存。超限子树与超深子树一样宽松化为无约束占位。
const maxNodes = 4096

// childListKeys 是值为子 schema 数组的键。
var childListKeys = map[string]bool{
	"oneOf":       true,
	"anyOf":       true,
	"allOf":       true,
	"prefixItems": true,
}

// opaqueKeys 的值是实例数据而不是子 schema，绝不下钻。
//
// 下钻会把用户数据里恰好叫 additionalProperties 的字段删掉——那是用户的
// 值，不是 schema 关键字。三个参考实现都踩过这个坑。
var opaqueKeys = map[string]bool{
	"default":  true,
	"const":    true,
	"enum":     true,
	"examples": true,
}

// Dialect 描述一个目标协议对 JSON Schema 的接受范围。零值表示全盘接受。
type Dialect struct {
	// Drop 是递归剔除的关键字。
	Drop []string
	// Allow 非空时按白名单收敛：表外的关键字一律剔除。
	//
	// 与 Drop 并存而不是取代它：Drop 说「这个键我明确知道不行」，Allow 说
	// 「这个表之外的我都不认」。黑名单永远追不全——$ref / $defs / oneOf /
	// allOf / prefixItems 这些结构性关键字漏一个，请求就原样发出去拿一个
	// 400 Invalid JSON payload ... Cannot find field，而我们连有损说明都
	// 报不出来（DroppedKeys 为空）。
	Allow []string
	// StringEnumOnly 为真时把 enum 收成 Gemini 可接受的形态：STRING 类型
	// 成员统一成字符串字面量，INTEGER 类型仅转换整数值成员，其余类型
	// （BOOLEAN/NUMBER/OBJECT/ARRAY）直接删 enum（LiteLLM _fix_enum_types 同规），
	// 避免把 boolean enum 错写成 type=BOOLEAN + enum=["true","false"] 触发 400。
	StringEnumOnly bool
	// PinConst 为真时在白名单剔除前把标量 const 改写成单值 enum（已有 enum
	// 时不动），保住「只能取这一个值」的约束而不是直接丢掉 const。
	PinConst bool
	// NormalizeAnyOfNullable 为真时把 anyOf 的 null 分支折进剩余分支的
	// nullable=true，单分支解包，多分支剥离 anyOf 兄弟键（Vertex issue 11164），
	// 防止 null 分支被大写成 Gemini 非法的 "NULL"。
	NormalizeAnyOfNullable bool
	// EnsureArrayItems 为真时给缺 items 或空 items 的 ARRAY 节点补 {"type":"object"}。
	EnsureArrayItems bool
	// UppercaseType 为真时把 type 取值转大写（gemini 的 OBJECT/STRING）。
	UppercaseType bool
	// CollapseUnionType 为真时把 type 联合数组折成首个非 null 成员 + nullable。
	CollapseUnionType bool
	// OmitEmptyProperties 为真时顶层 properties 为空对象则整体省略。
	OmitEmptyProperties bool
	// DropEmptyRequired 为真时剔除所有对象节点上空数组形态的 required: []。
	// JSON Schema 里空 required 与省略 required 完全等价（不要求任何键），
	// 因此删除不丢任何约束、不报 DroppedKeys；而 Gemini 的 OpenAPI Schema
	// 槽拒收显式空 required（Bifrost withoutEmptyRootRequired 同规）。
	DropEmptyRequired bool
}

// Empty 判断本方言是否什么都不改。
func (d Dialect) Empty() bool {
	return len(d.Drop) == 0 && len(d.Allow) == 0 && !d.StringEnumOnly &&
		!d.PinConst && !d.NormalizeAnyOfNullable && !d.EnsureArrayItems &&
		!d.UppercaseType && !d.CollapseUnionType && !d.OmitEmptyProperties &&
		!d.DropEmptyRequired
}

// Result 是一次归一化的结果。
type Result struct {
	// Out 是改写后的字节。Changed 为假时与入参逐字节相同。
	Out []byte
	// Changed 报告是否实际改写。未改写必须原样返回：请求体漂移会打掉
	// 上游的 prompt cache 前缀。
	Changed bool
	// DroppedKeys 是被剔除的关键字，已去重排序。
	//
	// 与 Changed 分开是因为两者语义不同：type 大写化与联合折叠是把同一
	// 约束换个写法，没丢任何信息；剔除 minLength 才是真把一条约束弄没了。
	// 只有后者值得报进有损诊断——否则 gemini 的每个带工具请求都会带一条
	// 说明，那个字段就再也指不出哪条路由真的削弱了请求。
	DroppedKeys []string
	// Omit 为真表示该 schema 应整体省略（对应 OmitEmptyProperties）。
	Omit bool
	// Truncated 为真表示有子树因超过深度上限而被原样保留。
	Truncated bool
}

// Normalize 按方言改写 schema。
//
// raw 非法 JSON 时返回 error，由调用方决定降级方式——本包不替调用方
// 编造一份 schema。
func Normalize(raw []byte, d Dialect) (Result, error) {
	if d.Empty() {
		return Result{Out: raw}, nil
	}
	var root any
	// UseNumber 保留 const/enum/default 里 64 位整数的原始十进制字面量，
	// 避免 float64 把 9007199254740993 静默改成 9007199254740992（F-06a 子项 1）。
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&root); err != nil {
		return Result{Out: raw}, err
	}
	// 拒绝尾随第二份 JSON 或垃圾字节（json.Unmarshal 本就会拒绝尾随内容）。
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return Result{Out: raw}, fmt.Errorf("schemadialect: multiple JSON values in schema")
		}
		return Result{Out: raw}, fmt.Errorf("schemadialect: trailing data after schema: %w", err)
	}
	st := &state{dialect: d, drop: dropSet(d.Drop), allow: dropSet(d.Allow)}
	walked := st.walk(root, 0)

	obj, isObj := walked.(map[string]any)
	if isObj && d.OmitEmptyProperties {
		if props, ok := obj["properties"].(map[string]any); ok && len(props) == 0 {
			return Result{Out: raw, DroppedKeys: st.droppedKeys(), Omit: true, Truncated: st.truncated}, nil
		}
	}

	out, err := json.Marshal(walked)
	if err != nil {
		return Result{Out: raw}, err
	}
	if !st.changed {
		// 没改写就返回原字节：重新 Marshal 会重排键序、改变空白，
		// 这本身就是请求体漂移。
		return Result{Out: raw, Truncated: st.truncated}, nil
	}
	return Result{Out: out, Changed: true, DroppedKeys: st.droppedKeys(), Truncated: st.truncated}, nil
}

type state struct {
	dialect   Dialect
	drop      map[string]bool
	allow     map[string]bool
	dropped   map[string]bool
	changed   bool
	truncated bool
	nodes     int
}

func (s *state) markDropped(key string) {
	s.changed = true
	if s.dropped == nil {
		s.dropped = map[string]bool{}
	}
	s.dropped[key] = true
}

func (s *state) droppedKeys() []string {
	if len(s.dropped) == 0 {
		return nil
	}
	out := make([]string, 0, len(s.dropped))
	for k := range s.dropped {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func dropSet(keys []string) map[string]bool {
	if len(keys) == 0 {
		return nil
	}
	s := make(map[string]bool, len(keys))
	for _, k := range keys {
		s[k] = true
	}
	return s
}

func (s *state) walk(node any, depth int) any {
	obj, ok := node.(map[string]any)
	if !ok {
		return node
	}
	s.nodes++
	if depth >= maxDepth || s.nodes > maxNodes {
		// 超深/超节点预算子树不再原样透传违禁关键字（会害上游 400 还自称已归一化），
		// 统一替换为无约束宽松占位并置 Truncated（F-06a 子项 3）。
		s.truncated = true
		s.changed = true
		return map[string]any{"description": "nested constraints omitted: depth limit"}
	}

	// anyOf 折叠/解包必须先于 const 归一与白名单剔除：单分支解包会把分支
	// 里的关键字合并进当前节点，若放在白名单之后合并，分支携带的
	// additionalProperties / minLength / const 等会绕过过滤原样泄进线上参数，
	// 或只把根级同名键报进 DroppedKeys 造成「报了已丢、实际照发」的假说明。
	if s.dialect.NormalizeAnyOfNullable {
		s.normalizeAnyOfNullable(obj)
	}
	// const 转 enum 必须排在白名单剔除之前：否则 const 不在 Allow 表内会先被删。
	if s.dialect.PinConst {
		s.normalizeConst(obj)
	}
	// 剔除排在下钻之前：$defs / oneOf 这些容器被白名单剔掉之后不该再下钻
	// 进一个已经不存在的子树，否则 dropped 与 truncated 会记上子树里的键，
	// 说明就指不出真正被削掉的是哪一条约束。
	for _, k := range sortedKeys(obj) {
		if s.drop[k] || (len(s.allow) > 0 && !s.allow[k]) {
			delete(obj, k)
			s.markDropped(k)
		}
	}
	s.normalizeType(obj)
	if s.dialect.EnsureArrayItems {
		s.ensureArrayItems(obj)
	}
	s.normalizeEnum(obj)
	if s.dialect.DropEmptyRequired {
		if req, ok := obj["required"].([]any); ok && len(req) == 0 {
			delete(obj, "required")
			// 无损清理（空集等价于省略）：只标 changed 以回写新字节，不记 dropped。
			s.changed = true
		}
	}

	for _, k := range sortedKeys(obj) {
		if opaqueKeys[k] || conditionalKeys[k] {
			continue
		}
		v := obj[k]
		switch {
		case childKeys[k]:
			obj[k] = s.walk(v, depth+1)
		case childMapKeys[k]:
			if m, ok := v.(map[string]any); ok {
				for _, name := range sortedKeys(m) {
					m[name] = s.walk(m[name], depth+1)
				}
			}
		case childListKeys[k]:
			if list, ok := v.([]any); ok {
				for i := range list {
					list[i] = s.walk(list[i], depth+1)
				}
			}
		}
	}
	return obj
}

// normalizeAnyOfNullable 在 normalizeType 大写化之前处理 anyOf：
//   - 非 null 分支为 0：整棵折成 type=string + nullable=true（与 pickType 全 null 兜底一致），
//     绝不让 "null" 被大写成 Gemini 非法的 "NULL"；
//   - 非 null 分支为 1（无论是否含 null）：解包单分支合并回父节点，避免单分支 anyOf
//     及 anyOf 兄弟键冲突；含 null 时置 nullable=true；
//   - 非 null 分支 >1：更新 anyOf 列表，含 null 时给各剩余分支置 nullable=true，并按
//     LiteLLM _filter_anyof_fields（Vertex issue 11164）剥离兄弟键、把 description 下沉各分支。
func (s *state) normalizeAnyOfNullable(obj map[string]any) {
	raw, ok := obj["anyOf"].([]any)
	if !ok || len(raw) == 0 {
		return
	}
	nonNull := make([]any, 0, len(raw))
	for _, br := range raw {
		bm, isMap := br.(map[string]any)
		if isMap {
			if bt, ok := bm["type"].(string); ok && strings.EqualFold(bt, "null") {
				continue
			}
		}
		nonNull = append(nonNull, br)
	}
	hasNull := len(nonNull) < len(raw)
	if !hasNull {
		// 不含 null 的 anyOf 不属本条规则，原样保留给后续 walk 处理。
		return
	}
	s.changed = true
	if len(nonNull) == 0 {
		delete(obj, "anyOf")
		obj["type"] = "string"
		obj["nullable"] = true
		return
	}
	if len(nonNull) == 1 {
		delete(obj, "anyOf")
		if bm, isMap := nonNull[0].(map[string]any); isMap {
			for k, v := range bm {
				obj[k] = v
			}
		}
		obj["nullable"] = true
		return
	}
	obj["anyOf"] = nonNull
	if hasNull {
		for _, br := range nonNull {
			if bm, isMap := br.(map[string]any); isMap {
				bm["nullable"] = true
			}
		}
	}
	// Vertex issue 11164：anyOf 与 type/default/description 等兄弟键同层会被拒。
	// 只保留 anyOf（外加已知无害的 nullable 由分支各自承载，父层也不留）。
	desc, hasDesc := obj["description"].(string)
	for k := range obj {
		if k != "anyOf" {
			delete(obj, k)
		}
	}
	if hasDesc {
		for _, br := range nonNull {
			if bm, isMap := br.(map[string]any); isMap {
				if _, exists := bm["description"]; !exists {
					bm["description"] = desc
				}
			}
		}
	}
}

// ensureArrayItems 保证 ARRAY 节点带非空 items；放在 normalizeType 之后、
// 子树 walk 之前，补进去的 "object" 会随子树 walk 一并大写成 "OBJECT"。
func (s *state) ensureArrayItems(obj map[string]any) {
	t, _ := obj["type"].(string)
	if !strings.EqualFold(t, "array") {
		return
	}
	items, exists := obj["items"]
	if !exists {
		obj["items"] = map[string]any{"type": "object"}
		s.changed = true
		return
	}
	if m, ok := items.(map[string]any); ok && len(m) == 0 {
		obj["items"] = map[string]any{"type": "object"}
		s.changed = true
	}
}

// normalizeType 折叠联合 type 并按方言大写化。
func (s *state) normalizeType(obj map[string]any) {
	raw, ok := obj["type"]
	if !ok {
		return
	}
	if list, isList := raw.([]any); isList && s.dialect.CollapseUnionType {
		picked, hasNull := pickType(list)
		obj["type"] = picked
		if hasNull {
			obj["nullable"] = true
		}
		s.changed = true
		raw = picked
	}
	if str, isStr := raw.(string); isStr && s.dialect.UppercaseType {
		if up := strings.ToUpper(str); up != str {
			obj["type"] = up
			s.changed = true
		}
	}
}

// normalizeConst 把标量 const 折成单值 enum（非 null 标量，已有 enum 不动）。
// 非 null 标量才能进 Gemini 的 string[] enum 语义；对象/数组/null const 留给
// 后面的白名单按普通不支持关键字删除并记 DroppedKeys。
func (s *state) normalizeConst(obj map[string]any) {
	v, ok := obj["const"]
	if !ok {
		return
	}
	if _, hasEnum := obj["enum"]; hasEnum {
		return
	}
	switch v.(type) {
	case string, bool, json.Number, float64:
		obj["enum"] = []any{v}
		delete(obj, "const")
		s.changed = true
	}
}

// normalizeEnum 按 Gemini 的类型约束清洗 enum：
//   - type=string（或无 type 但成员全为字符串的可推断节点、anyOf 含 string）：成员统一成字符串；
//   - type=integer：只接受整数值成员转字符串（json.Number 原样字面量不丢精度），
//     混入布尔/小数/非标量时整条删 enum 记 DroppedKeys；
//   - 其余类型（boolean/number/object/array）：enum 字符串与声明类型冲突，整条删 enum 记 DroppedKeys。
//
// 就地改成员而不是下钻：enum 的值是实例数据，opaqueKeys 那张表管的是
// 「不要把用户数据当子 schema 走一遍」，与这里改成员类型不冲突。
func (s *state) normalizeEnum(obj map[string]any) {
	if !s.dialect.StringEnumOnly {
		return
	}
	list, ok := obj["enum"].([]any)
	if !ok || len(list) == 0 {
		return
	}
	typ, _ := obj["type"].(string)
	if typ == "" && isUntypedStringEnum(obj, list) {
		obj["type"] = "string"
		if s.dialect.UppercaseType {
			obj["type"] = "STRING"
		}
		s.changed = true
		typ = "string"
	}
	isString := strings.EqualFold(typ, "string")
	if !isString {
		if anyOf, ok := obj["anyOf"].([]any); ok {
			for _, branch := range anyOf {
				if bm, ok := branch.(map[string]any); ok {
					if bt, ok := bm["type"].(string); ok && strings.EqualFold(bt, "string") {
						isString = true
						break
					}
				}
			}
		}
	}
	isInteger := strings.EqualFold(typ, "integer")
	if !isString && !isInteger {
		// R7-B3：BOOLEAN/NUMBER 等类型配 ["true","false"] 字符串枚举必然被上游拒，
		// 删 enum 保住正确的 type（boolean 本身也只有两个合法值）。
		delete(obj, "enum")
		s.markDropped("enum")
		return
	}
	out := make([]any, 0, len(list))
	for _, v := range list {
		if isInteger && !isString {
			if !isIntegerValue(v) {
				delete(obj, "enum")
				s.markDropped("enum")
				return
			}
		}
		str, ok := stringifyEnumMember(v)
		if !ok {
			// 对象或数组成员转不成标量字面量。整条删掉而不是留一个半截的
			// 枚举：留下来会让模型以为可选值只有能转的那几个，比没有约束更坏。
			delete(obj, "enum")
			s.markDropped("enum")
			return
		}
		out = append(out, str)
	}
	for i := range out {
		if out[i] != list[i] {
			obj["enum"] = out
			s.changed = true
			return
		}
	}
}

func isUntypedStringEnum(obj map[string]any, list []any) bool {
	for _, k := range []string{"properties", "items", "anyOf", "oneOf", "allOf", "$ref"} {
		if _, ok := obj[k]; ok {
			return false
		}
	}
	for _, v := range list {
		if _, ok := v.(string); !ok {
			return false
		}
	}
	return true
}

func isIntegerValue(v any) bool {
	switch n := v.(type) {
	case json.Number:
		s := n.String()
		if strings.HasPrefix(s, "-") {
			s = s[1:]
		}
		if s == "" {
			return false
		}
		for _, r := range s {
			if r < '0' || r > '9' {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// stringifyEnumMember 把一个标量成员转成它的 JSON 字面量字符串。
// 返回 ok=false 表示这个成员不是标量。
func stringifyEnumMember(v any) (string, bool) {
	switch t := v.(type) {
	case string:
		return t, true
	case bool:
		if t {
			return "true", true
		}
		return "false", true
	case nil:
		return "null", true
	case float64:
		// FormatFloat 而不是 fmt.Sprint：后者对 1e+06 之类输出科学记数法，
		// 与原 JSON 里的字面量不一致，模型按字符串匹配就对不上。
		return strconv.FormatFloat(t, 'f', -1, 64), true
	case json.Number:
		return t.String(), true
	default:
		return "", false
	}
}

// pickType 取首个非 null 成员，并报告联合里是否含 null。
// 全为 null 时退成 string——协议要求 type 必填且不接受 "null"。
func pickType(list []any) (string, bool) {
	hasNull := false
	picked := ""
	for _, item := range list {
		str, ok := item.(string)
		if !ok {
			continue
		}
		if strings.EqualFold(str, "null") {
			hasNull = true
			continue
		}
		if picked == "" {
			picked = str
		}
	}
	if picked == "" {
		picked = "string"
	}
	return picked, hasNull
}

// sortedKeys 让遍历顺序确定，否则 truncated 之类的标志会随 map 序抖动。
func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
