package codec_test

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

var openAISchemaNameRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func TestR57SanitizeOpenAIJSONSchemaName(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		changed bool
	}{
		{"", "response_schema", true},
		{"   ", "response_schema", true},
		{"order.schema", "order_schema", true},
		{"订单 schema/v1", "___schema_v1", true},
		{"Good_name-1", "Good_name-1", false},
		{strings.Repeat("a", 70), strings.Repeat("a", 64), true},
	}
	for _, tc := range cases {
		got, changed := codec.SanitizeOpenAIJSONSchemaName(tc.in)
		if got != tc.want || changed != tc.changed || !openAISchemaNameRE.MatchString(got) {
			t.Errorf("SanitizeOpenAIJSONSchemaName(%q) = (%q, %v), want (%q, %v)", tc.in, got, changed, tc.want, tc.changed)
		}
	}
}

func TestR57OutboundJSONSchemaNameBackfilledAndNonLoss(t *testing.T) {
	for _, proto := range []string{codec.ProtocolChatCompletions, codec.ProtocolResponses} {
		oc, ok := codec.Outbound(proto)
		if !ok {
			t.Fatalf("%s outbound missing", proto)
		}
		for _, tc := range []struct {
			name  string
			rf    *ir.ResponseFormat
			want  string
			verb  string
			check bool
		}{
			{name: "empty", rf: &ir.ResponseFormat{Kind: ir.ResponseFormatSchema, Schema: `{"type":"object"}`}, want: "response_schema", verb: "filled in "},
			{name: "badchars", rf: &ir.ResponseFormat{Kind: ir.ResponseFormatSchema, Name: "my.schema v2", Schema: `{"type":"object"}`}, want: "my_schema_v2", verb: "rewrote "},
			{name: "valid", rf: &ir.ResponseFormat{Kind: ir.ResponseFormatSchema, Name: "Keep-1", Schema: `{"type":"object"}`}, want: "Keep-1"},
			{name: "jsonobject", rf: &ir.ResponseFormat{Kind: ir.ResponseFormatJSON}, check: true},
		} {
			req := &ir.Request{
				Model:          "gpt-4o-mini",
				Messages:       []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
				ResponseFormat: tc.rf,
			}
			origName := ""
			if tc.rf != nil {
				origName = tc.rf.Name
			}
			raw, notes, err := oc.(codec.LossyEncoder).EncodeRequestLossy(req)
			if err != nil {
				t.Fatal(err)
			}
			var m map[string]any
			if err := json.Unmarshal(raw, &m); err != nil {
				t.Fatal(err)
			}
			if tc.check {
				if oc.Name() == codec.ProtocolChatCompletions {
					rf := m["response_format"].(map[string]any)
					if rf["type"] != "json_object" {
						t.Fatalf("json_object degraded: %s", raw)
					}
				} else {
					txt := m["text"].(map[string]any)
					if f, ok := txt["format"].(map[string]any); ok && f["type"] == "json_schema" {
						t.Fatalf("unexpected json_schema: %s", raw)
					}
				}
				continue
			}
			var gotName string
			if oc.Name() == codec.ProtocolChatCompletions {
				gotName = m["response_format"].(map[string]any)["json_schema"].(map[string]any)["name"].(string)
			} else {
				gotName = m["text"].(map[string]any)["format"].(map[string]any)["name"].(string)
			}
			if gotName != tc.want {
				t.Fatalf("%s %s: wire name = %q, want %q", proto, tc.name, gotName, tc.want)
			}
			if tc.rf.Name != origName {
				t.Fatalf("caller req.ResponseFormat.Name mutated: %q -> %q", origName, tc.rf.Name)
			}
			joined := strings.Join(notes, "\n")
			if tc.verb == "" {
				if strings.Contains(joined, "json_schema name") {
					t.Fatalf("unexpected name note: %v", notes)
				}
			} else {
				if !strings.Contains(joined, tc.verb+"response_format json_schema name") {
					t.Fatalf("missing note %q in %v", tc.verb, notes)
				}
				for _, d := range codec.DiagnosticsFromNotes(notes, "anthropic", proto, codec.StageEncodeRequest) {
					if d.Severity == codec.SeverityLoss {
						t.Fatalf("schema name backfill must be non-loss diagnostic: %+v", d)
					}
				}
			}
		}
	}
}
