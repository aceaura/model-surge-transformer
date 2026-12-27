package schemadialect

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"sort"
	"strings"
)

// ErrSchemaTooComplex 表示根级组合展平超出深度/分支/步数预算。
var ErrSchemaTooComplex = errors.New("tool schema root composition is too complex")

const (
	maxCompDepth    = 32
	maxCompBranches = 64
	maxCompSteps    = 4096
)

type compBranch struct {
	props        map[string]any
	required     []string
	addPropsFls  bool
	objectShaped bool
}

// FlattenRootComposition 把根级 oneOf/anyOf/allOf 展平成单个 type:"object" schema
// （R7-A2，移植 Bifrost schemas.FlattenRootComposition 语义）：
//   - properties 跨分支取并集，同名冲突定义收敛为属性级 anyOf（组内 allOf 合并时
//     先按属性级 allOf 合并同一组合体内的约束）；
//   - oneOf/anyOf 的 required 在备选之间取交集（同一备选内部的 allOf 先取并集）；
//   - 仅当所有展开分支都声明 additionalProperties:false 时才保留 false；
//   - 支持分支上的本地 $ref（#/$defs/... 与 #/definitions/...）与 $ref 约束兄弟键，
//     带 DFS 环保护与深度/分支/步数预算；超预算返回 ErrSchemaTooComplex 且不改输入；
//   - 根无组合关键字时零改动原样返回（字节级稳定，保住提示缓存前缀）。
func FlattenRootComposition(raw []byte) (out []byte, changed bool, err error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var root map[string]any
	if derr := dec.Decode(&root); derr != nil || root == nil {
		return raw, false, nil
	}
	hasComp := false
	for _, k := range []string{"oneOf", "anyOf", "allOf"} {
		if arr, ok := root[k].([]any); ok && len(arr) > 0 {
			hasComp = true
		}
	}
	if !hasComp {
		return raw, false, nil
	}

	base := branchFromMap(root)
	branches := []compBranch{base}
	steps := maxCompSteps

	for _, kw := range []string{"oneOf", "anyOf"} {
		arr, ok := root[kw].([]any)
		if !ok || len(arr) == 0 {
			continue
		}
		if len(arr) > maxCompBranches {
			return raw, false, fmt.Errorf("%w: %s alternatives exceed %d", ErrSchemaTooComplex, kw, maxCompBranches)
		}
		expanded := make([]compBranch, 0, len(arr))
		for _, alt := range arr {
			am, isMap := toSchemaMap(alt)
			if isMap && neverMatchesBranch(am) {
				continue
			}
			altBranches, xerr := expandCompBranch(alt, root, nil, 1, &steps)
			if xerr != nil {
				return raw, false, xerr
			}
			expanded, xerr = appendCompBranches(expanded, altBranches)
			if xerr != nil {
				return raw, false, xerr
			}
		}
		branches, err = combineCompBranches(branches, expanded)
		if err != nil {
			return raw, false, err
		}
	}

	if allOf, ok := root["allOf"].([]any); ok {
		for _, member := range allOf {
			mBranches, xerr := expandCompBranch(member, root, nil, 1, &steps)
			if xerr != nil {
				return raw, false, xerr
			}
			branches, xerr = combineCompBranches(branches, mBranches)
			if xerr != nil {
				return raw, false, xerr
			}
		}
	}

	outMap := map[string]any{}
	for k, v := range root {
		switch k {
		case "oneOf", "anyOf", "allOf", "type", "properties", "required":
			continue
		default:
			outMap[k] = v
		}
	}
	outMap["type"] = "object"

	mergedProps := map[string]any{}
	for _, b := range branches {
		mergeCompProps(mergedProps, b.props, "anyOf")
	}
	outMap["properties"] = mergedProps

	req := intersectBranchRequired(branches)
	if len(req) > 0 {
		sort.Strings(req)
		arr := make([]any, len(req))
		for i, s := range req {
			arr[i] = s
		}
		outMap["required"] = arr
	} else if origReq, ok := root["required"].([]any); ok && len(origReq) == 0 {
		outMap["required"] = []any{}
	}

	for _, b := range branches {
		if !b.objectShaped {
			// 非对象分支（如 anyOf:[string,number]）强压成 type:object 会把参数类型改掉，
			// 宁可保留原根组合不展平、也不塞 type:"object"。
			return raw, false, nil
		}
	}

	allFalse := len(branches) > 0
	for _, b := range branches {
		if !b.addPropsFls {
			allFalse = false
			break
		}
	}
	if allFalse {
		outMap["additionalProperties"] = false
	}

	b, merr := json.Marshal(outMap)
	if merr != nil {
		return raw, false, merr
	}
	return b, true, nil
}

func toSchemaMap(v any) (map[string]any, bool) {
	switch t := v.(type) {
	case map[string]any:
		return t, true
	case bool:
		if t {
			return map[string]any{}, true
		}
		return map[string]any{"not": map[string]any{}}, true
	default:
		return nil, false
	}
}

func branchFromMap(m map[string]any) compBranch {
	props := map[string]any{}
	if pm, ok := m["properties"].(map[string]any); ok {
		for k, v := range pm {
			props[k] = v
		}
	}
	b := compBranch{props: props, required: stringList(m["required"]), objectShaped: isObjectSchemaMap(m)}
	if ap, ok := m["additionalProperties"].(bool); ok && !ap {
		b.addPropsFls = true
	}
	return b
}

func stringList(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func neverMatchesBranch(m map[string]any) bool {
	if len(m) != 1 {
		return false
	}
	inner, ok := m["not"].(map[string]any)
	return ok && len(inner) == 0
}

var refAnnotationKeys = map[string]bool{
	"$ref": true, "description": true, "title": true, "$comment": true,
	"examples": true, "default": true, "deprecated": true,
}

// refConstrainingSiblings 返回 $ref 旁边的约束兄弟键（非注解键），无则返回 nil。
func refConstrainingSiblings(m map[string]any) map[string]any {
	if _, ok := m["$ref"]; !ok {
		return nil
	}
	out := map[string]any{}
	for k, v := range m {
		if !refAnnotationKeys[k] {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func cloneSeenRefs(seen map[string]bool) map[string]bool {
	cp := make(map[string]bool, len(seen))
	for k, v := range seen {
		cp[k] = v
	}
	return cp
}

func expandCompBranch(schema any, root map[string]any, seen map[string]bool, depth int, steps *int) ([]compBranch, error) {
	if depth > maxCompDepth {
		return nil, fmt.Errorf("%w: depth exceeds %d", ErrSchemaTooComplex, maxCompDepth)
	}
	*steps--
	if *steps < 0 {
		return nil, fmt.Errorf("%w: work steps exceeded", ErrSchemaTooComplex)
	}
	m, ok := toSchemaMap(schema)
	if !ok || m == nil {
		return []compBranch{branchFromMap(map[string]any{})}, nil
	}

	if sibs := refConstrainingSiblings(m); sibs != nil {
		refMap := map[string]any{"$ref": m["$ref"]}
		rb, err := expandCompBranch(refMap, root, cloneSeenRefs(seen), depth+1, steps)
		if err != nil {
			return nil, err
		}
		sb, err := expandCompBranch(sibs, root, cloneSeenRefs(seen), depth+1, steps)
		if err != nil {
			return nil, err
		}
		return combineCompBranches(rb, sb)
	}

	if seen == nil {
		seen = map[string]bool{}
	}
	resolved, resolvedRef := resolveCompRef(m, root, seen, depth, steps)
	if resolvedRef && refConstrainingSiblings(resolved) != nil {
		return expandCompBranch(resolved, root, seen, depth+1, steps)
	}

	branches := []compBranch{branchFromMap(resolved)}
	for _, kw := range []string{"oneOf", "anyOf"} {
		arr, ok := resolved[kw].([]any)
		if !ok {
			continue
		}
		if len(arr) > maxCompBranches {
			return nil, fmt.Errorf("%w: %s exceeds %d branches", ErrSchemaTooComplex, kw, maxCompBranches)
		}
		expanded := make([]compBranch, 0, len(arr))
		for _, alt := range arr {
			if am, isM := toSchemaMap(alt); isM && neverMatchesBranch(am) {
				continue
			}
			ab, xerr := expandCompBranch(alt, root, cloneSeenRefs(seen), depth+1, steps)
			if xerr != nil {
				return nil, xerr
			}
			expanded, xerr = appendCompBranches(expanded, ab)
			if xerr != nil {
				return nil, xerr
			}
		}
		var xerr error
		branches, xerr = combineCompBranches(branches, expanded)
		if xerr != nil {
			return nil, xerr
		}
	}
	if allOf, ok := resolved["allOf"].([]any); ok {
		for _, member := range allOf {
			mb, xerr := expandCompBranch(member, root, cloneSeenRefs(seen), depth+1, steps)
			if xerr != nil {
				return nil, xerr
			}
			branches, xerr = combineCompBranches(branches, mb)
			if xerr != nil {
				return nil, xerr
			}
		}
	}
	return branches, nil
}

func resolveCompRef(m map[string]any, root map[string]any, seen map[string]bool, depth int, steps *int) (map[string]any, bool) {
	cur := m
	followed := false
	for i := 0; i < maxCompDepth; i++ {
		ref, ok := cur["$ref"].(string)
		if !ok || seen[ref] {
			return cur, followed
		}
		seen[ref] = true
		next := resolveCompPointer(ref, root)
		if next == nil {
			return cur, followed
		}
		cur = next
		followed = true
		if refConstrainingSiblings(cur) != nil {
			return cur, followed
		}
	}
	return cur, followed
}

func resolveCompPointer(ref string, root map[string]any) map[string]any {
	if ref == "#" {
		return root
	}
	pointer := ref
	if un, err := url.PathUnescape(ref); err == nil {
		pointer = un
	}
	var collection map[string]any
	var token string
	switch {
	case strings.HasPrefix(pointer, "#/$defs/"):
		collection, _ = root["$defs"].(map[string]any)
		token = strings.TrimPrefix(pointer, "#/$defs/")
	case strings.HasPrefix(pointer, "#/definitions/"):
		collection, _ = root["definitions"].(map[string]any)
		token = strings.TrimPrefix(pointer, "#/definitions/")
	default:
		return nil
	}
	if strings.Contains(token, "/") || collection == nil {
		return nil
	}
	key := strings.ReplaceAll(strings.ReplaceAll(token, "~1", "/"), "~0", "~")
	out, _ := collection[key].(map[string]any)
	return out
}

func appendCompBranches(dst, src []compBranch) ([]compBranch, error) {
	if len(src) > maxCompBranches-len(dst) {
		return nil, fmt.Errorf("%w: expanded branches exceed %d", ErrSchemaTooComplex, maxCompBranches)
	}
	return append(dst, src...), nil
}

func combineCompBranches(left, right []compBranch) ([]compBranch, error) {
	if len(right) == 0 {
		return left, nil
	}
	if len(left) == 0 {
		return nil, nil
	}
	if len(left) > maxCompBranches/len(right) {
		return nil, fmt.Errorf("%w: combined branches exceed %d", ErrSchemaTooComplex, maxCompBranches)
	}
	combined := make([]compBranch, 0, len(left)*len(right))
	for _, l := range left {
		for _, r := range right {
			props := map[string]any{}
			mergeCompProps(props, l.props, "allOf")
			mergeCompProps(props, r.props, "allOf")
			combined = append(combined, compBranch{
				props:        props,
				required:     unionStrings(l.required, r.required),
				addPropsFls:  l.addPropsFls || r.addPropsFls,
				objectShaped: l.objectShaped && r.objectShaped,
			})
		}
	}
	return combined, nil
}

func mergeCompProps(dst, src map[string]any, comp string) {
	keys := make([]string, 0, len(src))
	for k := range src {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		val := src[k]
		existing, ok := dst[k]
		if !ok {
			dst[k] = val
			continue
		}
		if reflect.DeepEqual(existing, val) {
			continue
		}
		members := compMembers(existing, comp)
		dup := false
		for _, m := range members {
			if reflect.DeepEqual(m, val) {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		members = append(members, val)
		dst[k] = map[string]any{comp: members}
	}
}

func compMembers(val any, comp string) []any {
	if m, ok := val.(map[string]any); ok && len(m) == 1 {
		if arr, ok := m[comp].([]any); ok {
			return append([]any(nil), arr...)
		}
	}
	return []any{val}
}

func unionStrings(a, b []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(a)+len(b))
	for _, s := range a {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, s := range b {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func intersectBranchRequired(branches []compBranch) []string {
	if len(branches) == 0 {
		return nil
	}
	common := append([]string(nil), branches[0].required...)
	for _, b := range branches[1:] {
		present := map[string]bool{}
		for _, s := range b.required {
			present[s] = true
		}
		filtered := make([]string, 0, len(common))
		for _, s := range common {
			if present[s] {
				filtered = append(filtered, s)
			}
		}
		common = filtered
	}
	return common
}

func isObjectSchemaMap(m map[string]any) bool {
	if _, hasProps := m["properties"]; hasProps {
		return true
	}
	t, ok := m["type"]
	if !ok {
		return true
	}
	switch tv := t.(type) {
	case string:
		return strings.EqualFold(tv, "object")
	case []any:
		for _, item := range tv {
			s, isS := item.(string)
			if !isS || !strings.EqualFold(s, "object") {
				return false
			}
		}
		return len(tv) > 0
	default:
		return false
	}
}
