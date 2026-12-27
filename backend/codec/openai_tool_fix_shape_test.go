package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR55ShapeRequestOpenAISanitizesNonStrictAndStrictToolRegex(t *testing.T) {
	for _, proto := range []string{codec.ProtocolChatCompletions, codec.ProtocolResponses} {
		for _, strict := range []bool{false, true} {
			st := strict
			req := &ir.Request{
				Model:    "gpt-test",
				Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
				Tools: []ir.Tool{{
					Name:   "artifact",
					Strict: &st,
					Schema: `{"type":"object","properties":{"data":{"type":"string","pattern":"\\p{Cc}"}}}`,
				}},
			}
			notes := codec.ShapeRequest(req, proto, codec.Capabilities{})
			s := req.Tools[0].Schema
			if strings.Contains(s, `\p{Cc}`) || strings.Contains(s, `"pattern"`) {
				t.Errorf("%s strict=%v 非 strict 坏正则未清: %s", proto, strict, s)
			}
			var m map[string]any
			if err := json.Unmarshal([]byte(s), &m); err != nil {
				t.Fatal(err)
			}
			if strict {
				if m["additionalProperties"] != false {
					t.Errorf("strict 下 additionalProperties 应为 false: %s", s)
				}
			}
			joined := strings.Join(notes, "\n")
			if !strings.Contains(joined, "dropped tool schema") || !strings.Contains(joined, "Python re") {
				t.Errorf("%s strict=%v 未给出丢弃正则诊断注记: %v", proto, strict, notes)
			}
		}
	}
}
