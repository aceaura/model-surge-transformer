package schemadialect

import (
	"strings"
	"testing"
)

// TestSchemaDialectNumberPrecisionAndNotPolarity 钉住 F-06a 子项 1–3：
// 64 位整数 const/enum 字面量原样保留、尾随垃圾拒绝、not/if 条件子树极性不反转、
// 超深与超节点预算子树宽松化不泄违禁键。
func TestSchemaDialectNumberPrecisionAndNotPolarity(t *testing.T) {
	t.Run("64-bit integer literals survive re-marshal", func(t *testing.T) {
		d := Dialect{Drop: []string{"minLength"}}
		raw := []byte(`{"type":"object","minLength":3,"const":9007199254740993,"maximum":9223372036854775807,"minimum":18446744073709551615,"enum":[9007199254740993,9223372036854775807]}`)
		got, err := Normalize(raw, d)
		if err != nil {
			t.Fatalf("Normalize: %v", err)
		}
		if !got.Changed {
			t.Fatalf("expected minLength removal to trigger re-marshal")
		}
		for _, lit := range []string{"9007199254740993", "9223372036854775807", "18446744073709551615"} {
			if !strings.Contains(string(got.Out), lit) {
				t.Fatalf("integer literal %s lost precision: %s", lit, got.Out)
			}
		}
		if strings.Contains(string(got.Out), "9007199254740992") {
			t.Fatalf("float64 rounding corrupted const literal: %s", got.Out)
		}

		// StringEnumOnly 分支也要走 json.Number.String() 原样字符串化。
		se, err := Normalize([]byte(`{"type":"integer","enum":[9007199254740993]}`), Dialect{StringEnumOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(se.Out), `"9007199254740993"`) {
			t.Fatalf("StringEnumOnly mangled large int: %s", se.Out)
		}
	})

	t.Run("trailing JSON values or garbage rejected", func(t *testing.T) {
		d := Dialect{Drop: []string{"minLength"}}
		for _, bad := range []string{
			`{"type":"object"} {"type":"object"}`,
			`{"type":"object"} garbage`,
		} {
			if _, err := Normalize([]byte(bad), d); err == nil {
				t.Fatalf("expected error for %q", bad)
			}
		}
	})

	t.Run("not and if branches are not hollowed or polarity-flipped", func(t *testing.T) {
		d := Dialect{Drop: []string{"minimum"}}
		raw := `{"type":"object","minimum":1,"properties":{"x":{"type":"number","not":{"minimum":5},"if":{"minimum":10},"then":{"minimum":20},"else":{"minimum":30}}},"dependentSchemas":{"a":{"minimum":50}}}`
		got, err := Normalize([]byte(raw), d)
		if err != nil {
			t.Fatal(err)
		}
		out := string(got.Out)
		// 外层普通位置的 minimum 被剔除（根 1 与 properties.x 外层？x 外层只有 type/not，根 minimum:1 被删）。
		if strings.Contains(out, `"minimum":1,`) || strings.Contains(out, `"minimum":1}`) {
			t.Fatalf("outer minimum should be dropped: %s", out)
		}
		for _, lit := range []string{`"minimum":5`, `"minimum":10`, `"minimum":20`, `"minimum":30`, `"minimum":50`} {
			if !strings.Contains(out, lit) {
				t.Fatalf("conditional subtree constraint %s was stripped (polarity flip risk): %s", lit, out)
			}
		}
		if strings.Contains(out, `"not":{}`) {
			t.Fatalf("not hollowed into {} which is unsatisfiable: %s", out)
		}

		// 目标方言整体不支持 not：整棵删除 not 键并记 DroppedKeys，不留下残壳。
		dropNot := Dialect{Drop: []string{"not"}}
		g2, err := Normalize([]byte(`{"type":"object","not":{"minimum":5,"minimumExtra":1}}`), dropNot)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(g2.Out), `"not"`) || strings.Contains(string(g2.Out), "minimum") {
			t.Fatalf("dropped not must be removed whole: %s", g2.Out)
		}
		if len(g2.DroppedKeys) != 1 || g2.DroppedKeys[0] != "not" {
			t.Fatalf("expected DroppedKeys=[not], got %v", g2.DroppedKeys)
		}
	})

	t.Run("node budget bounds runaway trees", func(t *testing.T) {
		// 构造嵌套数组/属性超过 maxNodes 的宽深混合树，确认不挂死且报截断宽松化。
		// 用嵌套 properties 树（每层 3 个分支，~8 层即超 4096 节点）测试节点预算。
		var deepBranch func(int) string
		deepBranch = func(depth int) string {
			if depth == 0 {
				return `{"type":"string"}`
			}
			child := deepBranch(depth - 1)
			return `{"type":"object","properties":{"a":` + child + `,"b":` + child + `,"c":` + child + `}}`
		}
		raw := deepBranch(9)
		got, err := Normalize([]byte(raw), Dialect{Drop: []string{"nonexistent_kw"}})
		if err != nil {
			t.Fatal(err)
		}
		if !got.Truncated {
			t.Fatalf("expected node budget overflow to set Truncated on >4096-node tree")
		}
	})
}
