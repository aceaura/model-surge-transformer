package codec_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	transformer "github.com/aceaura/model-surge-transformer/backend"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// TestLossyRewriteAndForwardActionsMarkedLoss 钉住 F-05b①–③：Shape 中工具
// schema 被整体换空壳、具名 tool_choice 退化成 auto 必须报 SeverityLoss（Strict
// 拒绝）；纯组合根不被硬塞 type:object；合法缺 type 的 properties schema 仍按
// info 无损补齐。
func TestLossyRewriteAndForwardActionsMarkedLoss(t *testing.T) {
	baseMsg := []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}}

	t.Run("invalid json and non-object roots are loss", func(t *testing.T) {
		for _, schema := range []string{`{"type":"object",`, `[1,2]`, `"abc"`, `42`} {
			for _, out := range outboundNames() {
				req := &ir.Request{Model: "m", Messages: baseMsg, Tools: []ir.Tool{{Name: "f", Schema: schema}}}
				body, notes := lossyOf(t, out, req)
				if !json.Valid(body) {
					t.Fatalf("%s schema %s: body invalid: %s", out, schema, body)
				}
				diags := codec.DiagnosticsFromNotes(notes, "anthropic", out, codec.StageEncodeRequest)
				if !codec.HasLoss(diags) {
					t.Fatalf("%s schema %s must report loss, notes=%v diags=%+v", out, schema, notes, diags)
				}
			}
		}
	})

	t.Run("composition roots are not stuffed with type object", func(t *testing.T) {
		for _, schema := range []string{
			`{"anyOf":[{"type":"string"},{"type":"number"}]}`,
			`{"$ref":"#/$defs/Foo"}`,
			`{"not":{"type":"null"}}`,
			`{"const":"fixed"}`,
			`{"enum":["a","b"]}`,
		} {
			req := &ir.Request{Model: "m", Messages: baseMsg, Tools: []ir.Tool{{Name: "f", Schema: schema}}}
			notes := codec.ShapeRequest(req, codec.ProtocolAnthropic, codec.Capabilities{})
			var got map[string]any
			if err := json.Unmarshal([]byte(req.Tools[0].Schema), &got); err != nil {
				t.Fatalf("schema %s became invalid: %v", schema, err)
			}
			if _, hasType := got["type"]; hasType {
				t.Fatalf("composition root %s was stuffed with type=%v", schema, got["type"])
			}
			if codec.HasLoss(codec.DiagnosticsFromNotes(notes, "anthropic", "anthropic", codec.StageEncodeRequest)) {
				t.Fatalf("untouched composition root must not emit loss: %v", notes)
			}
		}

		// 纯对象分支的 oneOf/anyOf 在 Anthropic input_schema / Chat parameters 上改走
		// R7-A2 根展平：oneOf 被消除、替换成非矛盾的 type:"object" 对象并集，而非并存硬塞。
		objOneOf := `{"oneOf":[{"type":"object","properties":{"a":{"type":"string"}}}]}`
		for _, target := range []string{codec.ProtocolAnthropic, codec.ProtocolChatCompletions} {
			req := &ir.Request{Model: "m", Messages: baseMsg, Tools: []ir.Tool{{Name: "f", Schema: objOneOf}}}
			notes := codec.ShapeRequest(req, target, codec.Capabilities{})
			var got map[string]any
			if err := json.Unmarshal([]byte(req.Tools[0].Schema), &got); err != nil {
				t.Fatalf("flattened schema invalid: %v", err)
			}
			if got["type"] != "object" || got["oneOf"] != nil {
				t.Fatalf("object-only root oneOf should flatten to type:object without oneOf on %s, got %v", target, got)
			}
			if codec.HasLoss(codec.DiagnosticsFromNotes(notes, "anthropic", target, codec.StageEncodeRequest)) {
				t.Fatalf("flatten rewrite is info, must not emit loss: %v", notes)
			}
		}
	})

	t.Run("ordinary missing type with properties stays info", func(t *testing.T) {
		req := &ir.Request{Model: "m", Messages: baseMsg, Tools: []ir.Tool{{
			Name: "f", Schema: `{"properties":{"p":{"type":"string"}}}`,
		}}}
		notes := codec.ShapeRequest(req, codec.ProtocolAnthropic, codec.Capabilities{})
		if !strings.Contains(req.Tools[0].Schema, `"type":"object"`) {
			t.Fatalf("ordinary properties schema was not given type object: %s", req.Tools[0].Schema)
		}
		diags := codec.DiagnosticsFromNotes(notes, "anthropic", "anthropic", codec.StageEncodeRequest)
		if codec.HasLoss(diags) {
			t.Fatalf("type inference on plain properties schema is info, got loss: %+v", diags)
		}
	})

	t.Run("undeclared named tool_choice downgrade is loss and Strict rejects", func(t *testing.T) {
		for _, out := range outboundNames() {
			req := &ir.Request{
				Model: "m", Messages: baseMsg,
				Tools:      []ir.Tool{{Name: "real_tool", Schema: `{"type":"object","properties":{"x":{"type":"string"}}}`}},
				ToolChoice: &ir.ToolChoice{Mode: ir.ToolChoiceTool, Name: "ghost_tool"},
			}
			notes := codec.ShapeRequest(req.Clone(), out, capsOf(t, out))
			if !codec.HasLoss(codec.DiagnosticsFromNotes(notes, "anthropic", out, codec.StageEncodeRequest)) {
				t.Fatalf("%s named tool_choice downgrade to auto must be loss, notes=%v", out, notes)
			}
		}
		tr, _ := transformer.New(transformer.WithStrict(true))
		strictReq := &ir.Request{
			Model: "m", Messages: baseMsg,
			Tools:      []ir.Tool{{Name: "real_tool"}},
			ToolChoice: &ir.ToolChoice{Mode: ir.ToolChoiceTool, Name: "ghost_tool"},
		}
		_, err := tr.EncodeRequestFrom("anthropic", strictReq, transformer.Target{
			Protocol: codec.ProtocolAnthropic, NativeModel: "claude-x",
		})
		var unsup *transformer.UnsupportedSemanticError
		if !errors.As(err, &unsup) {
			t.Fatalf("Strict must reject undeclared tool_choice downgrade, got err=%v", err)
		}
	})
}

// fillObjectType 补 type 重编码时同样不得损坏根节点其它字段的 64 位整数精度。
func TestFillObjectTypePreservesLargeIntPrecision(t *testing.T) {
	req := &ir.Request{Model: "m", Tools: []ir.Tool{{
		Name: "f", Schema: `{"minimum":9007199254740993,"properties":{"x":{"type":"integer"}}}`,
	}}}
	codec.ShapeRequest(req, codec.ProtocolAnthropic, codec.Capabilities{})
	if !strings.Contains(req.Tools[0].Schema, "9007199254740993") || !strings.Contains(req.Tools[0].Schema, `"type":"object"`) {
		t.Fatalf("fillObjectType corrupted large integer or missed type: %s", req.Tools[0].Schema)
	}
}
