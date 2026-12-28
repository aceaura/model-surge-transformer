// Placement: backend/codec/gemini/r326pa_schema_int64_test.go
// Package: gemini (internal test package; lowercaseSchemaTypes is unexported).
package gemini

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestR326PASchemaInt64PrecisionPreserved 钉住 Gemini 入站 OpenAPI Schema 归一
// （lowercaseSchemaTypes）不得把 enum/const/default/minimum/maximum 里的 64 位
// 整数字面量经 float64  round-trip 静默改写。9007199254740993 (2^53+1) 与
// 9223372036854775807 (2^63-1) 这类 snowflake/大整数一旦变成 9007199254740992 /
// 9223372036854775808，工具参数的合法取值集合就被悄悄改坏（模型照着错误的 enum
// 字面量填参），与 schemadialect.Normalize 已修的 F-06a 精度保护同规。
func TestR326PASchemaInt64PrecisionPreserved(t *testing.T) {
	in := `{"type":"OBJECT","properties":{` +
		`"id":{"type":"INTEGER","enum":[9007199254740993,9007199254740995]},` +
		`"big":{"type":"INTEGER","default":9223372036854775807},` +
		`"pin":{"type":"INTEGER","const":9007199254740993},` +
		`"range":{"type":"INTEGER","minimum":9007199254740993,"maximum":9223372036854775806}}}`
	got := lowercaseSchemaTypes(json.RawMessage(in))
	for _, lit := range []string{
		"9007199254740993", "9007199254740995",
		"9223372036854775807", "9223372036854775806",
	} {
		if !strings.Contains(got, lit) {
			t.Errorf("大整数字面量 %s 被精度丢失改写，输出=%s", lit, got)
		}
	}
	// 反向：不得出现被 float64 舍入后的错误字面量。
	for _, bad := range []string{"9007199254740992", "9223372036854775808"} {
		if strings.Contains(got, bad) {
			t.Errorf("出现 float64 舍入错误值 %s，输出=%s", bad, got)
		}
	}
}

// TestR326PADecodeRequestToolSchemaInt64EndToEnd 走真实 DecodeRequest：客户端可见的
// 工具 schema（Tools[0].Schema）必须原样携带大整数 enum 字面量。
func TestR326PADecodeRequestToolSchemaInt64EndToEnd(t *testing.T) {
	body := []byte(`{
		"model":"gemini-2.5-pro",
		"contents":[{"role":"user","parts":[{"text":"hi"}]}],
		"tools":[{"functionDeclarations":[{
			"name":"lookup",
			"parameters":{"type":"OBJECT","properties":{
				"snowflake":{"type":"INTEGER","enum":[9007199254740993]}
			}}
		}]}]
	}`)
	req, err := DecodeRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(req.Tools) != 1 {
		t.Fatalf("tools=%d", len(req.Tools))
	}
	if !strings.Contains(req.Tools[0].Schema, "9007199254740993") {
		t.Errorf("工具 schema 大整数 enum 被改写: %s", req.Tools[0].Schema)
	}
}

// TestR326PAControlSmallIntAndLowering 是对照组：小整数与 type 小写化在修复前后
// 都必须正常工作（PASS），证明修复没有破坏既有归一语义。
func TestR326PAControlSmallIntAndLowering(t *testing.T) {
	in := `{"type":"OBJECT","properties":{"n":{"type":"INTEGER","enum":[1,2,3],"minimum":0,"maximum":10}}}`
	got := lowercaseSchemaTypes(json.RawMessage(in))
	var m map[string]any
	if err := json.Unmarshal([]byte(got), &m); err != nil {
		t.Fatalf("输出非合法 JSON: %v", err)
	}
	if m["type"] != "object" {
		t.Errorf("顶层 type 未小写: %v", m["type"])
	}
	n := m["properties"].(map[string]any)["n"].(map[string]any)
	if n["type"] != "integer" {
		t.Errorf("子 type 未小写: %v", n["type"])
	}
	enum := n["enum"].([]any)
	if len(enum) != 3 || enum[0] != float64(1) || enum[2] != float64(3) {
		t.Errorf("小整数 enum 被改: %v", enum)
	}
}
