package anthropic_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR56OutputConfigLookaroundSanitizedAndKept(t *testing.T) {
	rfSchema := `{"type":"object","properties":{"code":{"type":"string","pattern":"^(?=.{3,10}$)[a-z]+$"}}}`
	m, notes := encodeAnthropicWire(t, &ir.Request{
		Model: "claude-sonnet-4-6", MaxTokens: 128,
		Messages:       []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
		ResponseFormat: &ir.ResponseFormat{Kind: ir.ResponseFormatSchema, Schema: rfSchema},
	})
	gc := m["output_config"].(map[string]any)["format"].(map[string]any)["schema"].(map[string]any)
	codeProp := gc["properties"].(map[string]any)["code"].(map[string]any)
	if _, ok := codeProp["pattern"]; ok {
		t.Fatalf("output_config 内 lookaround pattern 未剔除: %v", codeProp)
	}
	if d, _ := codeProp["description"].(string); !strings.Contains(d, "lookaround") {
		t.Fatalf("lookaround 约束说明未写入 description: %v", codeProp)
	}
	joined := strings.Join(notes, "\n")
	if !strings.Contains(joined, "replaced response_format schema") {
		t.Fatalf("expected relaxed loss note for output_config pattern, got %v", notes)
	}
}

func TestR56OutputConfigUnresolvableOrCyclicRefOmitted(t *testing.T) {
	for _, rfSchema := range []string{
		`{"type":"object","properties":{"x":{"$ref":"#/$defs/Missing"}}}`,
		`{"type":"object","properties":{"x":{"$ref":"#/$defs/A"}},"$defs":{"A":{"$ref":"#/$defs/B"},"B":{"$ref":"#/$defs/A"}}}`,
	} {
		m, notes := encodeAnthropicWire(t, &ir.Request{
			Model: "claude-sonnet-4-6", MaxTokens: 128,
			Messages:       []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
			ResponseFormat: &ir.ResponseFormat{Kind: ir.ResponseFormatSchema, Schema: rfSchema},
		})
		if oc, ok := m["output_config"].(map[string]any); ok {
			if _, hasFmt := oc["format"]; hasFmt {
				t.Fatalf("不可编译 output_config.format 未省略: %s", rfSchema)
			}
		}
		if !strings.Contains(strings.Join(notes, "\n"), "omitted Anthropic output_config.format") {
			t.Fatalf("缺少省略 output_config.format 的有损说明: %v", notes)
		}
	}
}

func TestR56CyclicRefStrictToolDropsStrictKeepsSchema(t *testing.T) {
	schema := `{"type":"object","properties":{"a":{"$ref":"#/$defs/A"}},"$defs":{"A":{"$ref":"#/$defs/B"},"B":{"$ref":"#/$defs/A"}}}`
	m, notes := encodeAnthropicWire(t, &ir.Request{
		Model: "claude-sonnet-4-6", MaxTokens: 128,
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
		Tools:    []ir.Tool{{Name: "cyclic_tool", Schema: schema, Strict: anthStrictPtr(true)}},
	})
	tw := anthToolInputSchemas(m)[0]
	if _, has := tw["strict"]; has {
		t.Fatalf("循环 $ref strict 工具应剥 strict: %v", tw)
	}
	isc := tw["input_schema"].(map[string]any)
	if isc["$defs"] == nil {
		t.Fatalf("非 strict 回退须保留原 schema 的 $defs: %v", isc)
	}
	if !strings.Contains(strings.Join(notes, "\n"), `dropped strict flag on tool "cyclic_tool"`) {
		t.Fatalf("缺少剥 strict 说明: %v", notes)
	}
}
