package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r237zpbBool(b bool) *bool { return &b }

func r237zpbEncodeTools(t *testing.T, dst string, tools []ir.Tool) ([]map[string]any, []string) {
	t.Helper()
	oc, ok := codec.Outbound(dst)
	if !ok {
		t.Fatalf("outbound %s missing", dst)
	}
	le, ok := oc.(codec.LossyEncoder)
	if !ok {
		t.Fatalf("%s not lossy encoder", dst)
	}
	req := &ir.Request{
		Model: "gpt-4.1",
		Messages: []ir.Message{
			{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "store key value"}}},
			{Role: ir.RoleAssistant, Content: []ir.Block{{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "callWx9kLm2pQ7", Name: tools[0].Name, Input: `{"known":"a"}`}}}},
			{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockToolResult, ToolResult: &ir.ToolResult{ToolUseID: "callWx9kLm2pQ7", Content: []ir.Block{{Type: ir.BlockText, Text: "ok"}}}}}},
		},
		Tools: tools,
	}
	raw, notes, err := le.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy(%s): %v", dst, err)
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for _, tw := range body["tools"].([]any) {
		m := tw.(map[string]any)
		if fn, ok := m["function"].(map[string]any); ok {
			out = append(out, map[string]any{"strict": fn["strict"], "params": fn["parameters"]})
		} else {
			out = append(out, map[string]any{"strict": m["strict"], "params": m["parameters"]})
		}
	}
	return out, notes
}

func r237zpbCheckObjectClosed(t *testing.T, label string, obj map[string]any) {
	t.Helper()
	ap := obj["additionalProperties"]
	bval, isBool := ap.(bool)
	if !isBool || bval {
		t.Errorf("%s: strict schema additionalProperties must be boolean false, got %T %v (obj=%v)", label, ap, ap, obj)
	}
}

func TestR237ZPBChatStrictPatternPropsKeepsAddPropsFalse(t *testing.T) {
	schema := `{"type":"object","properties":{"known":{"type":"string"}},"required":["known"],"patternProperties":{"\\p{L}+":{"type":"integer"}},"additionalProperties":false}`
	out, notes := r237zpbEncodeTools(t, "chat_completions", []ir.Tool{{Name: "kv_tool", Schema: schema, Strict: r237zpbBool(true)}})
	tw := out[0]
	if tw["strict"] != true {
		t.Fatalf("wire tool must carry strict:true, got %v", tw["strict"])
	}
	params := tw["params"].(map[string]any)
	if params["additionalProperties"] != false {
		t.Errorf("strict chat parameters additionalProperties must be bool false after regex cleanup, got %T %v", params["additionalProperties"], params["additionalProperties"])
	}
	if _, has := params["patternProperties"]; has {
		t.Errorf("rejected patternProperties keys should be removed, still present: %v", params)
	}
	joined := strings.Join(notes, "\n")
	if !strings.Contains(joined, "Python re") {
		t.Errorf("expected regex-drop note, got %v", notes)
	}
	if strings.Contains(joined, "additionalProperties:false was relaxed") {
		t.Errorf("strict tool must not relax additionalProperties:false away from false: %v", notes)
	}
}

func TestR237ZPBResponsesStrictNestedPatternPropsKeepsAddPropsFalse(t *testing.T) {
	schema := `{"type":"object","properties":{"opts":{"type":"object","properties":{"k":{"type":"string"}},"patternProperties":{"(?=x)":{"type":"number"}},"additionalProperties":false}},"required":["opts"],"additionalProperties":false}`
	out, notes := r237zpbEncodeTools(t, "responses", []ir.Tool{{Name: "kv_tool", Schema: schema, Strict: r237zpbBool(true)}})
	tw := out[0]
	if tw["strict"] != true {
		t.Fatalf("responses tool must carry strict:true, got %v", tw["strict"])
	}
	params := tw["params"].(map[string]any)
	r237zpbCheckObjectClosed(t, "root", params)
	opts := params["properties"].(map[string]any)["opts"].(map[string]any)
	r237zpbCheckObjectClosed(t, "nested opts", opts)
	joined := strings.Join(notes, "\n")
	if !strings.Contains(joined, "Python re") {
		t.Errorf("expected regex-drop note on responses, got %v", notes)
	}
	if strings.Contains(joined, "additionalProperties:false was relaxed") {
		t.Errorf("strict tool must not emit false additionalProperties relaxation note: %v", notes)
	}
}

func TestR237ZPBControlNonStrictAndCleanStrictSchema(t *testing.T) {
	badPP := `{"type":"object","properties":{"known":{"type":"string"}},"patternProperties":{"\\p{L}+":{"type":"integer"}},"additionalProperties":false}`
	cleanTrue := `{"type":"object","properties":{"a":{"type":"string"}},"additionalProperties":true}`
	for _, dst := range []string{"chat_completions", "responses"} {
		out, notes := r237zpbEncodeTools(t, dst, []ir.Tool{
			{Name: "loose_kv", Schema: badPP, Strict: r237zpbBool(false)},
			{Name: "strict_clean", Schema: cleanTrue, Strict: r237zpbBool(true)},
		})
		looseParams := out[0]["params"].(map[string]any)
		if _, ok := looseParams["additionalProperties"].(map[string]any); !ok {
			t.Errorf("%s control: non-strict patternProperties compensation must still widen additionalProperties to schema map, got %v", dst, looseParams["additionalProperties"])
		}
		strictParams := out[1]["params"].(map[string]any)
		if strictParams["additionalProperties"] != false {
			t.Errorf("%s control: clean strict tool with additionalProperties:true must still narrow to false, got %v", dst, strictParams["additionalProperties"])
		}
		if !strings.Contains(strings.Join(notes, "\n"), "Python re") {
			t.Errorf("%s control: missing regex-drop note: %v", dst, notes)
		}
	}
}
