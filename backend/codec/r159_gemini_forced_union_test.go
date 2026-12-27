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

func TestGeminiForcedBareRootUnionAvoidsParametersJSONSchema(t *testing.T) {
	oc, ok := codec.Outbound("gemini")
	if !ok {
		t.Fatal("no gemini outbound")
	}
	ld := oc.(codec.LossyEncoder)
	schemas := map[string]string{
		"oneOf":    `{"oneOf":[{"type":"object","properties":{"a":{"type":"string"}}},{"type":"object","properties":{"b":{"type":"number"}}}]}`,
		"refUnion": `{"$ref":"#/$defs/u","$defs":{"u":{"anyOf":[{"type":"object","properties":{"a":{"type":"string"}}},{"const":"x"}]}}}`,
		"constUnion": `{"anyOf":[{"const":"a"},{"const":"b"}]}`,
	}
	choices := map[string]*ir.ToolChoice{
		"any":  {Mode: ir.ToolChoiceAny},
		"tool": {Mode: ir.ToolChoiceTool, Name: "lookup"},
		"allow": {Mode: ir.ToolChoiceAny, AllowedTools: []string{"lookup"}},
	}
	for model := range map[string]bool{"gemini-2.5-flash": true, "gemini-3-pro-preview": true} {
		for sName, sch := range schemas {
			for cName, tc := range choices {
				req := &ir.Request{
					Model:      model,
					Messages:   []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "pick"}}}},
					Tools:      []ir.Tool{{Name: "lookup", Description: "d", Schema: sch}},
					ToolChoice: tc,
				}
				body, notes, err := ld.EncodeRequestLossy(req)
				if err != nil {
					t.Fatalf("%s %s %s: %v", model, sName, cName, err)
				}
				var w struct {
					Tools []struct {
						FunctionDeclarations []map[string]json.RawMessage `json:"functionDeclarations"`
					} `json:"tools"`
					ToolConfig map[string]any `json:"toolConfig"`
				}
				if err := json.Unmarshal(body, &w); err != nil {
					t.Fatal(err)
				}
				decl := w.Tools[0].FunctionDeclarations[0]
				if _, bad := decl["parametersJsonSchema"]; bad {
					t.Errorf("%s/%s/%s: forced bare root union still in parametersJsonSchema: %s", model, sName, cName, decl["parametersJsonSchema"])
				}
				rawP, hasP := decl["parameters"]
				if !hasP {
					t.Errorf("%s/%s/%s: parameters missing", model, sName, cName)
				} else {
					var pm map[string]any
					if err := json.Unmarshal(rawP, &pm); err != nil {
						t.Fatal(err)
					}
					if _, u := pm["oneOf"]; u {
						t.Errorf("%s/%s/%s: parameters still root oneOf: %v", model, sName, cName, pm)
					}
					if _, u := pm["anyOf"]; u {
						t.Errorf("%s/%s/%s: parameters still root anyOf: %v", model, sName, cName, pm)
					}
					if typ, _ := pm["type"].(string); !strings.EqualFold(typ, "object") {
						t.Errorf("%s/%s/%s: parameters type=%v, want OBJECT", model, sName, cName, pm["type"])
					}
				}
				if len(notes) == 0 {
					t.Errorf("%s/%s/%s: expected diagnostic note for forced bare union rewrite, got none", model, sName, cName)
				}
			}
		}
	}
}

func TestGeminiBareRootUnionNonForcedAndAllowlistExclusionUnchanged(t *testing.T) {
	oc, _ := codec.Outbound("gemini")
	ld := oc.(codec.LossyEncoder)
	sch := `{"oneOf":[{"type":"object","properties":{"a":{"type":"string"}}},{"type":"object","properties":{"b":{"type":"number"}}}]}`
	for name, tc := range map[string]*ir.ToolChoice{
		"nil":   nil,
		"auto":  {Mode: ir.ToolChoiceAuto},
		"other": {Mode: ir.ToolChoiceAny, AllowedTools: []string{"other_tool"}},
	} {
		// AllowedTools other_tool triggers AllowlistNarrow (zero intersection -> mode none); test it separately
		req := &ir.Request{
			Model:      "gemini-2.5-flash",
			Messages:   []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "pick"}}}},
			Tools:      []ir.Tool{{Name: "lookup", Description: "d", Schema: sch}},
			ToolChoice: tc,
		}
		body, _, err := ld.EncodeRequestLossy(req)
		if err != nil {
			t.Fatal(err)
		}
		var w struct {
			Tools []struct {
				FunctionDeclarations []map[string]json.RawMessage `json:"functionDeclarations"`
			} `json:"tools"`
		}
		if err := json.Unmarshal(body, &w); err != nil {
			t.Fatal(err)
		}
		decl := w.Tools[0].FunctionDeclarations[0]
		if _, ok := decl["parametersJsonSchema"]; !ok {
			t.Errorf("%s: non-forced bare root union must stay on parametersJsonSchema: %s", name, body)
		}
	}
}
