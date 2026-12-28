package schemadialect

// Placement: backend/codec/schemadialect/r350hc_strict_enum_nullable_test.go
// Package: schemadialect
//
// R350 W32 Lane C：StrictOpenAI 把可选属性拉进 required 后用 widenNullable 补宽
// nullable 以保住可选语义，但只放宽 type：属性带 enum/const 时 null 不在候选值
// 里，type:["string","null"] 的 null 分支是死分支——null 仍被 enum/const 拒掉，
// 可选属性事实上变必填，可选语义静默丢失。anyOf 早退路径同理（父层 enum 照样
// 拒 null）。以下钉住：可选 enum/const 属性归一后必须真的接受 null；对照组钉住
// 普通可选字符串的既有补宽、必填 enum 属性不被误放宽。

import (
	"encoding/json"
	"testing"
)

// r350hcNullOK 判一个 schema 节点是否接受 JSON null 实例（只覆盖夹具涉及的
// 关键字子集：type/enum/const/anyOf/allOf/oneOf，布尔 schema 按 JSON Schema 语义）。
func r350hcNullOK(v any) bool {
	switch s := v.(type) {
	case bool:
		return s
	case map[string]any:
		if t, ok := s["type"]; ok {
			switch tv := t.(type) {
			case string:
				if tv != "null" {
					return false
				}
			case []any:
				found := false
				for _, x := range tv {
					if xs, ok := x.(string); ok && xs == "null" {
						found = true
					}
				}
				if !found {
					return false
				}
			}
		}
		if e, ok := s["enum"].([]any); ok {
			found := false
			for _, x := range e {
				if x == nil {
					found = true
				}
			}
			if !found {
				return false
			}
		}
		if c, ok := s["const"]; ok && c != nil {
			return false
		}
		if a, ok := s["anyOf"].([]any); ok {
			anyOK := false
			for _, b := range a {
				if r350hcNullOK(b) {
					anyOK = true
				}
			}
			if !anyOK {
				return false
			}
		}
		if a, ok := s["allOf"].([]any); ok {
			for _, b := range a {
				if !r350hcNullOK(b) {
					return false
				}
			}
		}
		if a, ok := s["oneOf"].([]any); ok {
			n := 0
			for _, b := range a {
				if r350hcNullOK(b) {
					n++
				}
			}
			if n != 1 {
				return false
			}
		}
		return true
	default:
		return true
	}
}

func r350hcPropSchema(t *testing.T, out []byte, prop string) map[string]any {
	t.Helper()
	var root map[string]any
	if err := json.Unmarshal(out, &root); err != nil {
		t.Fatalf("归一化输出不是合法 JSON: %v\n%s", err, out)
	}
	props, _ := root["properties"].(map[string]any)
	m, _ := props[prop].(map[string]any)
	if m == nil {
		t.Fatalf("属性 %q 不在输出里:\n%s", prop, out)
	}
	return m
}

// 可选 enum 属性：拉进 required 后必须真的接受 null，否则可选语义丢失。
func TestR350HCStrictOptionalEnumAdmitsNull(t *testing.T) {
	raw := []byte(`{"type":"object","properties":{"mode":{"type":"string","enum":["fast","slow"]}},"required":[]}`)
	res, err := StrictOpenAI(raw)
	if err != nil {
		t.Fatalf("StrictOpenAI: %v", err)
	}
	m := r350hcPropSchema(t, res.Out, "mode")
	if !r350hcNullOK(m) {
		t.Errorf("可选 enum 属性归一后不接受 null（事实上变必填）：%s", res.Out)
	}
}

// 可选 const 属性：同款缺口（const 单值同样拒 null）。
func TestR350HCStrictOptionalConstAdmitsNull(t *testing.T) {
	raw := []byte(`{"type":"object","properties":{"flag":{"type":"string","const":"on"}},"required":[]}`)
	res, err := StrictOpenAI(raw)
	if err != nil {
		t.Fatalf("StrictOpenAI: %v", err)
	}
	m := r350hcPropSchema(t, res.Out, "flag")
	if !r350hcNullOK(m) {
		t.Errorf("可选 const 属性归一后不接受 null：%s", res.Out)
	}
}

// 可选属性带 anyOf + 父层 enum：anyOf 补 null 分支不能绕过父层 enum。
func TestR350HCStrictOptionalEnumWithAnyOfAdmitsNull(t *testing.T) {
	raw := []byte(`{"type":"object","properties":{"mode":{"enum":["a","b"],"anyOf":[{"type":"string"}]}},"required":[]}`)
	res, err := StrictOpenAI(raw)
	if err != nil {
		t.Fatalf("StrictOpenAI: %v", err)
	}
	m := r350hcPropSchema(t, res.Out, "mode")
	if !r350hcNullOK(m) {
		t.Errorf("可选 anyOf+enum 属性归一后不接受 null：%s", res.Out)
	}
}

// 对照：普通可选字符串的既有 type 补宽不受影响。
func TestR350HCStrictOptionalPlainStringAdmitsNull(t *testing.T) {
	raw := []byte(`{"type":"object","properties":{"note":{"type":"string"}},"required":[]}`)
	res, err := StrictOpenAI(raw)
	if err != nil {
		t.Fatalf("StrictOpenAI: %v", err)
	}
	m := r350hcPropSchema(t, res.Out, "note")
	if !r350hcNullOK(m) {
		t.Errorf("普通可选字符串归一后不接受 null：%s", res.Out)
	}
}

// 对照：必填 enum 属性不被误放宽（原本就在 required 里，不走补宽）。
func TestR350HCStrictRequiredEnumUntouched(t *testing.T) {
	raw := []byte(`{"type":"object","properties":{"mode":{"type":"string","enum":["fast","slow"]}},"required":["mode"]}`)
	res, err := StrictOpenAI(raw)
	if err != nil {
		t.Fatalf("StrictOpenAI: %v", err)
	}
	m := r350hcPropSchema(t, res.Out, "mode")
	if r350hcNullOK(m) {
		t.Errorf("必填 enum 属性被误放宽成可 null：%s", res.Out)
	}
	if typ, _ := m["type"].(string); typ != "string" {
		t.Errorf("必填 enum 属性的 type 被改写：%s", res.Out)
	}
}
