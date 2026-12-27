package anthropic

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// Anthropic 上游拒收纯空白 system 文本块（text content blocks must contain
// non-whitespace text）。Chat/Gemini 入站的空白 system 段或直连 EncodeRequest
// 都必须把纯空白 system 文本块滤掉：全空时省略 system，混杂时保留非空白原文。
func TestWhitespaceOnlySystemTextBlocksOmitted(t *testing.T) {
	for _, tc := range []struct {
		name     string
		system   []ir.Block
		wantNone bool
	}{
		{
			name: "mixed keeps non-whitespace verbatim",
			system: []ir.Block{
				{Type: ir.BlockText, Text: "  \n"},
				{Type: ir.BlockText, Text: "  be terse  "},
				{Type: ir.BlockText, Text: "\t"},
			},
		},
		{
			name:     "all whitespace omits system",
			system:   []ir.Block{{Type: ir.BlockText, Text: " "}, {Type: ir.BlockText, Text: "\t\n"}},
			wantNone: true,
		},
	} {
		for _, path := range []string{"EncodeRequestLossy", "EncodeRequest"} {
			t.Run(tc.name+"/"+path, func(t *testing.T) {
				req := &ir.Request{
					Model: "m", MaxTokens: 64,
					System:   tc.system,
					Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
				}
				var body []byte
				var err error
				if path == "EncodeRequestLossy" {
					oc := outboundCodec{}
					body, _, err = oc.EncodeRequestLossy(req)
				} else {
					body, err = EncodeRequest(req)
				}
				if err != nil {
					t.Fatalf("encode: %v", err)
				}
				var w map[string]any
				if err := json.Unmarshal(body, &w); err != nil {
					t.Fatalf("unmarshal: %v", err)
				}
				rawSys, ok := w["system"]
				if tc.wantNone {
					if ok {
						t.Fatalf("all-whitespace system still emitted: %v (body=%s)", rawSys, body)
					}
					return
				}
				arr, ok := rawSys.([]any)
				if !ok || len(arr) != 1 {
					t.Fatalf("system blocks = %v, want 1 non-whitespace block", rawSys)
				}
				b0 := arr[0].(map[string]any)
				if b0["text"] != "  be terse  " {
					t.Errorf("non-whitespace text altered or wrong: %v", b0["text"])
				}
				if strings.Contains(string(body), `"text":"  \n"`) {
					t.Errorf("whitespace-only block leaked: %s", body)
				}
			})
		}
	}
}
