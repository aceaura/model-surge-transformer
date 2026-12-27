package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r250vaDecodeChat(tc string) (*ir.Request, error) {
	in, _ := codec.Inbound(codec.ProtocolChatCompletions)
	body := `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}],` +
		`"tools":[{"type":"function","function":{"name":"alpha","parameters":{"type":"object","properties":{}}}},` +
		`{"type":"function","function":{"name":"beta","parameters":{"type":"object","properties":{}}}}],` +
		`"tool_choice":` + tc + `}`
	return in.DecodeRequest([]byte(body))
}

func r250vaExpectChat400(t *testing.T, label, tc string) {
	t.Helper()
	r, err := r250vaDecodeChat(tc)
	if err == nil {
		t.Errorf("%s: malformed allowed_tools decoded without error (tool_choice=%+v); want 400", label, r.ToolChoice)
		return
	}
	irErr, ok := err.(*ir.Error)
	if !ok || irErr.StatusCode != 400 {
		t.Errorf("%s: error = %T (%v), want *ir.Error with status 400", label, err, err)
	}
}

func r250vaEncodeMap(t *testing.T, outProto string, req *ir.Request) map[string]any {
	t.Helper()
	oc, _ := codec.Outbound(outProto)
	le := oc.(codec.LossyEncoder)
	b, _, err := le.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("%s EncodeRequestLossy: %v", outProto, err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("%s body not JSON: %v (%s)", outProto, err, b)
	}
	return m
}

func TestR250VAChatAllowedToolsMissingInnerObjectRejected(t *testing.T) {
	for _, tc := range []string{
		`{"type":"allowed_tools"}`,
		`{"type":"allowed_tools","allowed_tools":null}`,
		`{"type":"allowed_tools","allowed_tools":{}}`,
	} {
		r250vaExpectChat400(t, "missing inner allowed_tools "+tc, tc)
	}
}

func TestR250VAChatAllowedToolsMissingModeRejected(t *testing.T) {
	for _, tc := range []string{
		`{"type":"allowed_tools","allowed_tools":{"tools":[{"type":"function","function":{"name":"alpha"}}]}}`,
		`{"type":"allowed_tools","allowed_tools":{"mode":"","tools":[{"type":"function","function":{"name":"alpha"}}]}}`,
	} {
		r250vaExpectChat400(t, "missing/empty mode "+tc, tc)
	}
}

func TestR250VAChatAllowedToolsMissingOrEmptyToolsRejected(t *testing.T) {
	for _, tc := range []string{
		`{"type":"allowed_tools","allowed_tools":{"mode":"auto"}}`,
		`{"type":"allowed_tools","allowed_tools":{"mode":"auto","tools":null}}`,
		`{"type":"allowed_tools","allowed_tools":{"mode":"auto","tools":[]}}`,
		`{"type":"allowed_tools","allowed_tools":{"mode":"required","tools":[]}}`,
	} {
		r250vaExpectChat400(t, "missing/null/empty tools "+tc, tc)
	}
}

func TestR250VAChatAllowedToolsPositive(t *testing.T) {
	auto, err := r250vaDecodeChat(`{"type":"allowed_tools","allowed_tools":{"mode":"auto","tools":[{"type":"function","function":{"name":"alpha"}}]}}`)
	if err != nil || auto.ToolChoice == nil || auto.ToolChoice.Mode != ir.ToolChoiceAuto || len(auto.ToolChoice.AllowedTools) != 1 || auto.ToolChoice.AllowedTools[0] != "alpha" {
		t.Fatalf("valid auto allowlist broken: req=%+v err=%v", auto, err)
	}
	mc := r250vaEncodeMap(t, codec.ProtocolChatCompletions, auto)
	if mc["tool_choice"] != "auto" || len(mc["tools"].([]any)) != 1 {
		t.Fatalf("Chat narrowed auto allowlist wrong: %v", mc)
	}

	anyTC, err := r250vaDecodeChat(`{"type":"allowed_tools","allowed_tools":{"mode":"required","tools":[{"type":"function","function":{"name":"beta"}}]}}`)
	if err != nil || anyTC.ToolChoice == nil || anyTC.ToolChoice.Mode != ir.ToolChoiceAny || len(anyTC.ToolChoice.AllowedTools) != 1 || anyTC.ToolChoice.AllowedTools[0] != "beta" {
		t.Fatalf("valid required allowlist broken: req=%+v err=%v", anyTC, err)
	}
	ma := r250vaEncodeMap(t, codec.ProtocolAnthropic, anyTC)
	if ma["tool_choice"].(map[string]any)["type"] != "any" || len(ma["tools"].([]any)) != 1 {
		t.Fatalf("Anthropic narrowed required allowlist wrong: %v", ma)
	}

	// Locked contracts: invalid mode still 400; non-function-only tools still decode with notes and empty function allowlist.
	if _, err := r250vaDecodeChat(`{"type":"allowed_tools","allowed_tools":{"mode":"bogus","tools":[{"type":"function","function":{"name":"alpha"}}]}}`); err == nil {
		t.Errorf("bogus mode should still be 400")
	}
	mcp, err := r250vaDecodeChat(`{"type":"allowed_tools","allowed_tools":{"mode":"auto","tools":[{"type":"mcp","server_label":"s"}]}}`)
	if err != nil || mcp.ToolChoice == nil || len(mcp.ToolChoice.AllowedTools) != 0 || len(mcp.DecodeNotes) == 0 {
		t.Fatalf("all-MCP allowlist contract broken: tc=%+v notes=%v err=%v", mcp.ToolChoice, mcp.DecodeNotes, err)
	}
	joined := strings.Join(mcp.DecodeNotes, "; ")
	if !strings.Contains(joined, "non-function selector") {
		t.Fatalf("all-MCP note missing selector wording: %s", joined)
	}
}
