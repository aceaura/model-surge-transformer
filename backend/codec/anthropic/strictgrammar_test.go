package anthropic_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func anthStrictPtr(b bool) *bool { return &b }

func encodeAnthropicWire(t *testing.T, req *ir.Request) (map[string]any, []string) {
	t.Helper()
	oc, ok := codec.Outbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("anthropic outbound missing")
	}
	raw, notes, err := oc.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m, notes
}

func anthToolInputSchemas(m map[string]any) []map[string]any {
	out := []map[string]any{}
	for _, tw := range m["tools"].([]any) {
		out = append(out, tw.(map[string]any))
	}
	return out
}

func TestB2StrictToolSanitizedAndOutputConfigSanitized(t *testing.T) {
	// oneOf 放在属性级（根级组合已由 R7-A2 FlattenRootComposition 展平），验证 B2 清洗器递归处理。
	toolSchema := `{"type":"object","properties":{"n":{"type":"integer","minimum":1},"kind":{"oneOf":[{"type":"string"},{"type":"integer"}]}},"required":["n"]}`
	rfSchema := `{"type":"object","properties":{"v":{"type":"string","maxLength":10}}}`
	m, notes := encodeAnthropicWire(t, &ir.Request{
		Model: "claude-sonnet-4-6", MaxTokens: 128,
		Messages:       []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
		Tools:          []ir.Tool{{Name: "f", Schema: toolSchema, Strict: anthStrictPtr(true)}},
		ResponseFormat: &ir.ResponseFormat{Kind: ir.ResponseFormatSchema, Schema: rfSchema},
	})
	tw := anthToolInputSchemas(m)[0]
	if tw["strict"] != true {
		t.Fatalf("strict must be kept: %v", tw)
	}
	isc := tw["input_schema"].(map[string]any)
	kindProp := isc["properties"].(map[string]any)["kind"].(map[string]any)
	if kindProp["oneOf"] != nil || kindProp["anyOf"] == nil || isc["additionalProperties"] != false {
		t.Fatalf("input_schema not sanitized for grammar: %v", isc)
	}
	nProp := isc["properties"].(map[string]any)["n"].(map[string]any)
	if nProp["minimum"] != nil || !strings.Contains(nProp["description"].(string), "minimum value: 1") {
		t.Fatalf("minimum must move to description: %v", nProp)
	}

	gc := m["output_config"].(map[string]any)["format"].(map[string]any)["schema"].(map[string]any)
	if gc["additionalProperties"] != false {
		t.Fatalf("output_config schema must set additionalProperties:false: %v", gc)
	}
	vProp := gc["properties"].(map[string]any)["v"].(map[string]any)
	if vProp["maxLength"] != nil || !strings.Contains(vProp["description"].(string), "maximum length: 10") {
		t.Fatalf("maxLength must move to description in output_config: %v", vProp)
	}
	joined := strings.Join(notes, "\n")
	if !strings.Contains(joined, "replaced tool schema") || !strings.Contains(joined, "replaced response_format schema") {
		t.Fatalf("expected loss notes for grammar-relaxed constraints, got %v", notes)
	}
}

func TestB2UnfitStrictToolDropsStrictKeepsOriginalSchema(t *testing.T) {
	schema := `{"type":"object","additionalProperties":true,"properties":{"a":{"type":"string","minimum":"x"}}}`
	m, notes := encodeAnthropicWire(t, &ir.Request{
		Model: "claude-sonnet-4-6", MaxTokens: 128,
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
		Tools:    []ir.Tool{{Name: "open_tool", Schema: schema, Strict: anthStrictPtr(true)}},
	})
	tw := anthToolInputSchemas(m)[0]
	if _, has := tw["strict"]; has {
		t.Fatalf("unfit strict tool must drop strict flag: %v", tw)
	}
	if tw["input_schema"].(map[string]any)["additionalProperties"] != true {
		t.Fatalf("non-strict fallback must preserve original input_schema verbatim: %v", tw["input_schema"])
	}
	if !strings.Contains(strings.Join(notes, "\n"), "dropped strict flag on tool \"open_tool\"") {
		t.Fatalf("missing strict drop loss note: %v", notes)
	}
}

func TestB2NonStrictToolSchemaNotSanitized(t *testing.T) {
	schema := `{"type":"object","properties":{"a":{"type":"string","minLength":5},"k":{"oneOf":[{"type":"string"},{"type":"number"}]}}}`
	m, notes := encodeAnthropicWire(t, &ir.Request{
		Model: "claude-sonnet-4-6", MaxTokens: 128,
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
		Tools:    []ir.Tool{{Name: "loose", Schema: schema, Strict: anthStrictPtr(false)}},
	})
	tw := anthToolInputSchemas(m)[0]
	isc := tw["input_schema"].(map[string]any)
	if isc["properties"].(map[string]any)["k"].(map[string]any)["oneOf"] == nil || isc["additionalProperties"] != nil || tw["strict"] != false {
		t.Fatalf("non-strict tool schema must not be sanitized: %v", tw)
	}
	if strings.Contains(strings.Join(notes, "\n"), "strict") {
		t.Fatalf("unexpected strict notes for strict:false tool: %v", notes)
	}
}

func TestB2WholeRequestGrammarBudgetOverflow(t *testing.T) {
	// 工具数超 20：25 个 strict 工具全部剥 strict，schema 原样保留
	tools := make([]ir.Tool, 0, 25)
	for i := 0; i < 25; i++ {
		tools = append(tools, ir.Tool{
			Name: fmt.Sprintf("t%02d", i), Schema: `{"type":"object","properties":{"a":{"type":"string"}}}`,
			Strict: anthStrictPtr(true),
		})
	}
	m, notes := encodeAnthropicWire(t, &ir.Request{
		Model: "claude-sonnet-4-6", MaxTokens: 128,
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
		Tools:    tools,
	})
	for _, tw := range anthToolInputSchemas(m) {
		if _, has := tw["strict"]; has {
			t.Fatalf("budget overflow must strip strict from all strict tools: %v", tw)
		}
	}
	if !strings.Contains(strings.Join(notes, "\n"), "25/20") {
		t.Fatalf("budget note must include tools ratio: %v", notes)
	}

	// 跨槽位合并 optional 预算：output_config 20 个可选 + 工具 8 个可选 = 28 > 24 → 工具剥 strict，output_config 保留
	// rf 侧按每组 2 个可选属性拆成子对象，使单节点 grammar branches（2^opt*(N-opt+1)）不爆 2048 预算，
	// 只让 optional 总数 20+8=28 超 24（每节点分支指标与 LiteLLM schema_grammar_branch_count 一致）。
	mkProps := func(prefix string, n int) string {
		if n > 8 {
			groups := (n + 1) / 2
			props := map[string]any{}
			var reqKeys []string
			for g := 0; g < groups; g++ {
				sub := map[string]any{}
				for k := g * 2; k < n && k < (g+1)*2; k++ {
					sub[fmt.Sprintf("%s%d", prefix, k)] = map[string]any{"type": "string"}
				}
				gk := fmt.Sprintf("%s_g%d", prefix, g)
				props[gk] = map[string]any{"type": "object", "properties": sub}
				reqKeys = append(reqKeys, gk)
			}
			// 根分组属性 required（根层贡献 0 个可选），仅内层 20 个属性可选。
			b, _ := json.Marshal(map[string]any{"type": "object", "properties": props, "required": reqKeys})
			return string(b)
		}
		props := map[string]any{}
		for i := 0; i < n; i++ {
			props[fmt.Sprintf("%s%d", prefix, i)] = map[string]any{"type": "string"}
		}
		b, _ := json.Marshal(map[string]any{"type": "object", "properties": props})
		return string(b)
	}
	m2, notes2 := encodeAnthropicWire(t, &ir.Request{
		Model: "claude-sonnet-4-6", MaxTokens: 128,
		Messages:       []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
		Tools:          []ir.Tool{{Name: "opt_tool", Schema: mkProps("t", 8), Strict: anthStrictPtr(true)}},
		ResponseFormat: &ir.ResponseFormat{Kind: ir.ResponseFormatSchema, Schema: mkProps("r", 20)},
	})
	if _, has := anthToolInputSchemas(m2)[0]["strict"]; has {
		t.Fatalf("combined optional budget overflow must strip strict on tool")
	}
	if m2["output_config"] == nil || m2["output_config"].(map[string]any)["format"] == nil {
		t.Fatal("output_config schema constraint must be kept when dropping tool strict")
	}
	if !strings.Contains(strings.Join(notes2, "\n"), "28/24") {
		t.Fatalf("combined optional budget note expected 28/24, got %v", notes2)
	}
}
