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

type r254xbDeclForReq interface {
	DeclarationHeadersForRequest(d codec.Declarations, req *ir.Request) map[string]string
}

func r254xbBetaTokens(h map[string]string) map[string]int {
	out := map[string]int{}
	for _, tok := range strings.Split(h["anthropic-beta"], ",") {
		tok = strings.TrimSpace(tok)
		if tok != "" {
			out[tok]++
		}
	}
	return out
}

func TestR254XBAnthropicBetaHeadersDerivedFromRequestBody(t *testing.T) {
	oc, ok := codec.Outbound("anthropic")
	if !ok {
		t.Fatalf("anthropic outbound missing")
	}
	dfr, ok := oc.(r254xbDeclForReq)
	if !ok {
		t.Fatalf("anthropic outbound does not implement DeclarationHeadersForRequest")
	}
	req := &ir.Request{
		Model:             "claude-sonnet-4-5",
		MaxTokens:         1024,
		Messages:          []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
		McpServers:        json.RawMessage(`[{"type":"url","url":"https://mcp.example.com/sse","name":"demo"}]`),
		ContextManagement: json.RawMessage(`{"edits":[{"type":"clear_tool_uses_20250919"}]}`),
		Diagnostics:       json.RawMessage(`{"previous_message_id":"msg_prev123"}`),
	}
	d := codec.Declarations{Betas: []string{"custom-beta-1", "structured-outputs-2025-12-15"}}
	h := dfr.DeclarationHeadersForRequest(d, req)
	if h["anthropic-version"] != "2023-06-01" {
		t.Fatalf("anthropic-version = %q, want 2023-06-01", h["anthropic-version"])
	}
	toks := r254xbBetaTokens(h)
	for _, want := range []string{
		"mcp-client-2025-11-20", "context-management-2025-06-27", "cache-diagnosis-2026-04-07",
		"custom-beta-1", "structured-outputs-2025-12-15",
	} {
		if toks[want] != 1 {
			t.Fatalf("anthropic-beta token %q count = %d, header = %q", want, toks[want], h["anthropic-beta"])
		}
	}
	var mcpPrefix, cmPrefix, diagPrefix int
	for tok := range toks {
		if strings.HasPrefix(tok, "mcp-client-") {
			mcpPrefix++
		}
		if strings.HasPrefix(tok, "context-management-") {
			cmPrefix++
		}
		if strings.HasPrefix(tok, "cache-diagnosis-") {
			diagPrefix++
		}
	}
	if mcpPrefix != 1 || cmPrefix != 1 || diagPrefix != 1 {
		t.Fatalf("duplicate prefix families in %q", h["anthropic-beta"])
	}
	body, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("EncodeRequest: %v", err)
	}
	var wire map[string]any
	if err := json.Unmarshal(body, &wire); err != nil {
		t.Fatalf("body json: %v", err)
	}
	for _, k := range []string{"mcp_servers", "context_management", "diagnostics"} {
		if _, ok := wire[k]; !ok {
			t.Fatalf("request body missing %s: %s", k, string(body))
		}
	}
}

func TestR254XBPositiveBetaHeadersUserTokensNotDuplicatedAndAbsentNil(t *testing.T) {
	oc, _ := codec.Outbound("anthropic")
	de, ok := oc.(codec.DeclarationEncoder)
	if !ok {
		t.Fatalf("anthropic outbound lacks DeclarationEncoder")
	}
	d := codec.Declarations{Betas: []string{"mcp-client-2025-11-20", "context-management-2025-06-27", "custom-beta-9"}}
	hPlain := de.DeclarationHeaders(d)
	if hPlain["anthropic-version"] != "2023-06-01" {
		t.Fatalf("default version wrong: %q", hPlain["anthropic-version"])
	}
	toks := r254xbBetaTokens(hPlain)
	if toks["mcp-client-2025-11-20"] != 1 || toks["context-management-2025-06-27"] != 1 || toks["custom-beta-9"] != 1 {
		t.Fatalf("user tokens altered in plain headers: %q", hPlain["anthropic-beta"])
	}
	if _, has := hPlain["anthropic-beta"]; has {
		hEmpty := de.DeclarationHeaders(codec.Declarations{})
		if _, ok := hEmpty["anthropic-beta"]; ok {
			t.Fatalf("empty betas must omit anthropic-beta header")
		}
	} else {
		t.Fatalf("non-empty betas missing anthropic-beta header")
	}
	// If request-aware interface is present, user same-prefix tokens must suppress derived versions.
	if dfr, ok := oc.(r254xbDeclForReq); ok {
		req := &ir.Request{McpServers: json.RawMessage(`[{"type":"url","url":"https://x","name":"x"}]`)}
		h2 := dfr.DeclarationHeadersForRequest(d, req)
		t2 := r254xbBetaTokens(h2)
		if t2["mcp-client-2025-11-20"] != 1 || t2["mcp-client-2025-04-04"] != 0 {
			t.Fatalf("user mcp-client token duplicated or replaced: %q", h2["anthropic-beta"])
		}
	}
}
