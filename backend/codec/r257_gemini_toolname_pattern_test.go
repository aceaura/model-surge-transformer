package codec_test

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

var r251waGeminiNameRe = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_.:-]{0,127}$`)

type r251waGeminiWire struct {
	Tools []struct {
		FunctionDeclarations []struct {
			Name string `json:"name"`
		} `json:"functionDeclarations"`
	} `json:"tools"`
	ToolConfig *struct {
		FunctionCallingConfig struct {
			Mode                 string   `json:"mode"`
			AllowedFunctionNames []string `json:"allowedFunctionNames"`
		} `json:"functionCallingConfig"`
	} `json:"toolConfig"`
	Contents []struct {
		Role  string `json:"role"`
		Parts []struct {
			FunctionCall *struct {
				Name string `json:"name"`
			} `json:"functionCall"`
			FunctionResponse *struct {
				Name string `json:"name"`
			} `json:"functionResponse"`
		} `json:"parts"`
	} `json:"contents"`
}

func r251waEncodeGemini(t *testing.T, req *ir.Request) (r251waGeminiWire, []string) {
	t.Helper()
	oc, ok := codec.Outbound("gemini")
	if !ok {
		t.Fatal("gemini outbound missing")
	}
	body, notes, err := oc.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy: %v", err)
	}
	var w r251waGeminiWire
	if err := json.Unmarshal(body, &w); err != nil {
		t.Fatalf("unmarshal gemini request: %v\n%s", err, body)
	}
	return w, notes
}

func r251waGeminiDeclNames(w r251waGeminiWire) []string {
	var out []string
	for _, g := range w.Tools {
		for _, d := range g.FunctionDeclarations {
			out = append(out, d.Name)
		}
	}
	return out
}

func r251waHasString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func TestR251WAGeminiToolNamePatternSanitized(t *testing.T) {
	longName := strings.Repeat("ns.", 45) + "tail" // >128 bytes, allowed chars only
	req := &ir.Request{
		Model: "gemini-2.5-pro",
		Tools: []ir.Tool{
			{Name: "weather.get", Schema: `{"type":"object"}`},
			{Name: "1weather", Schema: `{"type":"object"}`},
			{Name: "foo bar", Schema: `{"type":"object"}`},
			{Name: "foo$bar:baz-qux", Schema: `{"type":"object"}`},
			{Name: longName, Schema: `{"type":"object"}`},
			{Name: "_already_ok", Schema: `{"type":"object"}`},
		},
		ToolChoice: &ir.ToolChoice{
			Mode:         ir.ToolChoiceTool,
			Name:         "1weather",
			AllowedTools: []string{"1weather"},
		},
		Messages: []ir.Message{
			{Role: ir.RoleAssistant, Content: []ir.Block{
				{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "toolu_01WxAbCdEf", Name: "1weather", Input: `{"q":1}`}},
			}},
			{Role: ir.RoleUser, Content: []ir.Block{
				{Type: ir.BlockToolResult, ToolResult: &ir.ToolResult{ToolUseID: "toolu_01WxAbCdEf", Content: []ir.Block{{Type: ir.BlockText, Text: "sunny"}}}},
			}},
		},
	}
	w, notes := r251waEncodeGemini(t, req)
	decls := r251waGeminiDeclNames(w)
	if len(decls) != 6 {
		t.Fatalf("decl count = %d, want 6: %v", len(decls), decls)
	}
	seen := map[string]bool{}
	for _, d := range decls {
		if !r251waGeminiNameRe.MatchString(d) {
			t.Errorf("decl name %q violates Gemini ^[a-zA-Z_][a-zA-Z0-9_.:-]{0,127}$", d)
		}
		if seen[d] {
			t.Errorf("duplicate sanitized decl name %q", d)
		}
		seen[d] = true
	}
	if !seen["weather.get"] {
		t.Errorf("valid Gemini dotted name weather.get must be preserved verbatim, got %v", decls)
	}
	if !seen["_already_ok"] {
		t.Errorf("valid underscore name must be preserved verbatim, got %v", decls)
	}
	declSet := map[string]bool{}
	for _, d := range decls {
		declSet[d] = true
	}
	for _, bad := range []string{"1weather", "foo bar", "foo$bar:baz-qux"} {
		if declSet[bad] {
			t.Errorf("raw invalid name %q leaked into declarations", bad)
		}
	}

	// toolConfig allowedFunctionNames must be renamed and point at declared names.
	if w.ToolConfig == nil || len(w.ToolConfig.FunctionCallingConfig.AllowedFunctionNames) != 1 {
		t.Fatalf("toolConfig allowedFunctionNames missing: %+v", w.ToolConfig)
	}
	for _, afn := range w.ToolConfig.FunctionCallingConfig.AllowedFunctionNames {
		if !declSet[afn] {
			t.Errorf("allowedFunctionNames %q not in renamed declarations %v", afn, decls)
		}
		if afn == "1weather" {
			t.Errorf("allowedFunctionNames still has unrenamed 1weather")
		}
	}

	// History functionCall and functionResponse names must match renamed declaration.
	var fcNames, frNames []string
	for _, c := range w.Contents {
		for _, p := range c.Parts {
			if p.FunctionCall != nil {
				fcNames = append(fcNames, p.FunctionCall.Name)
			}
			if p.FunctionResponse != nil {
				frNames = append(frNames, p.FunctionResponse.Name)
			}
		}
	}
	if len(fcNames) != 1 || !declSet[fcNames[0]] || fcNames[0] == "1weather" {
		t.Errorf("history functionCall names = %v, must be renamed and declared", fcNames)
	}
	if len(frNames) != 1 || len(fcNames) != 1 || frNames[0] != fcNames[0] {
		t.Errorf("functionResponse names = %v must match functionCall names %v", frNames, fcNames)
	}
	joinedNotes := strings.Join(notes, "\n")
	if !strings.Contains(joinedNotes, "rewrote tool name") {
		t.Errorf("expected rewrite note for tool names, got %v", notes)
	}
}

func TestR251WAGeminiToolNameCollisionAndReverse(t *testing.T) {
	origs := []string{"1foo", "_1foo", "foo bar", "foo_bar"}
	req := &ir.Request{
		Model: "gemini-2.5-pro",
		Tools: []ir.Tool{
			{Name: origs[0], Schema: `{"type":"object"}`},
			{Name: origs[1], Schema: `{"type":"object"}`},
			{Name: origs[2], Schema: `{"type":"object"}`},
			{Name: origs[3], Schema: `{"type":"object"}`},
		},
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
	}
	w1, _ := r251waEncodeGemini(t, req)
	w2, _ := r251waEncodeGemini(t, req)
	d1, d2 := r251waGeminiDeclNames(w1), r251waGeminiDeclNames(w2)
	if strings.Join(d1, ",") != strings.Join(d2, ",") {
		t.Fatalf("non-deterministic names: %v vs %v", d1, d2)
	}
	uniq := map[string]bool{}
	for _, d := range d1 {
		uniq[d] = true
	}
	if len(uniq) != 4 {
		t.Errorf("collision collapsed distinct tools into %d names: %v", len(uniq), d1)
	}

	oc, _ := codec.Outbound("gemini")
	forward, reverse := codec.ToolNameRewrites(req, oc.Caps())
	// Only "1foo" and "foo bar" need rewriting; "_1foo" and "foo_bar" are already valid.
	if len(forward) != 2 || len(reverse) != 2 {
		t.Fatalf("ToolNameRewrites forward=%v reverse=%v, want 2 entries each", forward, reverse)
	}
	for _, validOrig := range []string{"_1foo", "foo_bar"} {
		if _, ok := forward[validOrig]; ok {
			t.Errorf("already-valid Gemini name %q must not be in forward rewrites: %v", validOrig, forward)
		}
	}
	for orig, wire := range forward {
		if wire == orig || wire == "_1foo" || wire == "foo_bar" {
			t.Errorf("rename %q -> %q is unchanged or collides with valid tool name", orig, wire)
		}
		if back, ok := reverse[wire]; !ok || back != orig {
			t.Errorf("reverse[%q] = %q, want %q", wire, back, orig)
		}
	}
	resp := &ir.Response{Content: []ir.Block{
		{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "callWxRa1kLm2p", Name: forward["1foo"], Input: "{}"}},
		{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "callWxRb2pQr8s", Name: forward["foo bar"], Input: "{}"}},
	}}
	if n := codec.RestoreToolNamesInResponse(resp, reverse); n != 2 {
		t.Errorf("RestoreToolNamesInResponse restored %d, want 2", n)
	}
	if resp.Content[0].ToolUse.Name != "1foo" || resp.Content[1].ToolUse.Name != "foo bar" {
		t.Errorf("restored names wrong: %q %q", resp.Content[0].ToolUse.Name, resp.Content[1].ToolUse.Name)
	}
	evs := []ir.Event{{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{
		Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "callWxRc3tUv9w", Name: forward["foo bar"], Input: "{}"},
	}}}
	if n := codec.RestoreToolNamesInEvents(evs, reverse); n != 1 || evs[0].Block.ToolUse.Name != "foo bar" {
		t.Errorf("stream event restored n=%d name=%q, want 1 / foo bar", n, evs[0].Block.ToolUse.Name)
	}
}

func TestR251WAPositiveGeminiValidToolNamesUntouched(t *testing.T) {
	names := []string{"weather.get", "ns:fetch-tool_2", "_private"}
	req := &ir.Request{
		Model: "gemini-2.5-pro",
		Tools: []ir.Tool{
			{Name: names[0], Schema: `{"type":"object"}`},
			{Name: names[1], Schema: `{"type":"object"}`},
			{Name: names[2], Schema: `{"type":"object"}`},
		},
		Messages: []ir.Message{
			{Role: ir.RoleAssistant, Content: []ir.Block{
				{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "callWxNs9kLm2p", Name: "ns:fetch-tool_2", Input: "{}"}},
			}},
		},
	}
	w, notes := r251waEncodeGemini(t, req)
	decls := r251waGeminiDeclNames(w)
	if strings.Join(decls, ",") != strings.Join(names, ",") {
		t.Errorf("valid names changed: got %v want %v", decls, names)
	}
	for _, n := range notes {
		if strings.Contains(n, "rewrote tool name") {
			t.Errorf("unexpected tool name rewrite note: %s", n)
		}
	}
	oc, _ := codec.Outbound("gemini")
	forward, reverse := codec.ToolNameRewrites(req, oc.Caps())
	if len(forward) != 0 || len(reverse) != 0 {
		t.Errorf("expected empty rename maps for valid names, got %v %v", forward, reverse)
	}
}

func TestR251WAPositiveAnthropicToolNameCharsetUnchanged(t *testing.T) {
	oc, _ := codec.Outbound("anthropic")
	req := &ir.Request{
		Model:    "claude-sonnet-4-5",
		Tools:    []ir.Tool{{Name: "weather.get", Schema: `{"type":"object"}`}},
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
	}
	body, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	var w struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(body, &w); err != nil {
		t.Fatal(err)
	}
	if len(w.Tools) != 1 || w.Tools[0].Name != "weather_get" {
		t.Fatalf("Anthropic restricted charset should turn weather.get into weather_get, got %+v", w.Tools)
	}
	if !r251waHasString([]string{w.Tools[0].Name}, "weather_get") || len(w.Tools) != 1 {
		t.Fatalf("unexpected Anthropic tool declarations: %+v", w.Tools)
	}
}
