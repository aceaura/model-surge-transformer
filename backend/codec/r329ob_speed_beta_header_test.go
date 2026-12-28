// Placement: backend/codec/r329ob_speed_beta_header_test.go
// Package: codec_test (external; exercises the public RequestDeclarationHeaders
// helper across the registered anthropic outbound, same layer as r254xb/r260_w3_c).
//
// Lane B (R329-W25): anthropic beta body param `speed` requires the
// anthropic-beta token fast-mode-2026-02-01 (ir.Request.Speed docstring; the token
// is an official anthropic beta, anthropic SDK anthropic_beta_param). The outbound
// writes speed into the body but DeclarationHeadersForRequest must also derive the
// fast-mode beta header, exactly as it already does for mcp_servers /
// context_management / diagnostics. Without it the upstream rejects/ignores speed.
package codec_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// r329obTokens splits the anthropic-beta header into a token count map.
func r329obTokens(h map[string]string) map[string]int {
	out := map[string]int{}
	for _, tok := range strings.Split(h["anthropic-beta"], ",") {
		tok = strings.TrimSpace(tok)
		if tok != "" {
			out[tok]++
		}
	}
	return out
}

// r329obHeaders computes the declaration headers for an anthropic-bound request.
func r329obHeaders(t *testing.T, d codec.Declarations, req *ir.Request) map[string]string {
	t.Helper()
	oc, ok := codec.Outbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("anthropic outbound not registered")
	}
	return codec.RequestDeclarationHeaders(d, oc, req)
}

// r329obSpeedReq builds a minimal anthropic request carrying the given speed value.
func r329obSpeedReq(speed string) *ir.Request {
	return &ir.Request{
		Model:     "claude-opus-5",
		MaxTokens: 256,
		Messages:  []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
		Speed:     speed,
	}
}

// TestR329OBAnthropicSpeedFastDerivesFastModeBeta is the core bug: a client that
// sends speed:"fast" in the body without declaring the beta header must still get
// the fast-mode-2026-02-01 token derived, or the upstream will not honor speed.
func TestR329OBAnthropicSpeedFastDerivesFastModeBeta(t *testing.T) {
	h := r329obHeaders(t, codec.Declarations{}, r329obSpeedReq("fast"))
	toks := r329obTokens(h)
	if toks["fast-mode-2026-02-01"] != 1 {
		t.Fatalf("fast-mode-2026-02-01 token count = %d, want 1; anthropic-beta = %q", toks["fast-mode-2026-02-01"], h["anthropic-beta"])
	}
}

// TestR329OBAnthropicSpeedFastBodyAndHeaderTogether pins the end-to-end contract:
// the body keeps speed:"fast" AND the derived header carries the beta token, so the
// parameter actually reaches the upstream in an accepted form.
func TestR329OBAnthropicSpeedFastBodyAndHeaderTogether(t *testing.T) {
	req := r329obSpeedReq("fast")
	oc, _ := codec.Outbound(codec.ProtocolAnthropic)
	body, err := oc.EncodeRequest(req.Clone())
	if err != nil {
		t.Fatalf("EncodeRequest: %v", err)
	}
	if !strings.Contains(string(body), `"speed":"fast"`) {
		t.Fatalf("body lost speed:fast: %s", body)
	}
	h := r329obHeaders(t, codec.Declarations{}, req)
	if !strings.Contains(h["anthropic-beta"], "fast-mode-2026-02-01") {
		t.Fatalf("derived header missing fast-mode beta: %q", h["anthropic-beta"])
	}
}

// TestR329OBControlMcpServersDerivesBeta is a positive control that must PASS
// pre-fix: the existing mcp_servers beta derivation keeps working.
func TestR329OBControlMcpServersDerivesBeta(t *testing.T) {
	req := r329obSpeedReq("")
	req.McpServers = []byte(`[{"type":"url","url":"https://mcp.example.com/sse","name":"demo"}]`)
	h := r329obHeaders(t, codec.Declarations{}, req)
	if r329obTokens(h)["mcp-client-2025-11-20"] != 1 {
		t.Fatalf("mcp-client beta not derived: %q", h["anthropic-beta"])
	}
}

// TestR329OBControlClientDeclaredFastModeNotDuplicated is a positive control that
// must PASS pre-fix and post-fix: a client-declared fast-mode token is preserved
// exactly once (the derivation must not append a duplicate same-prefix token).
func TestR329OBControlClientDeclaredFastModeNotDuplicated(t *testing.T) {
	d := codec.Declarations{Betas: []string{"fast-mode-2026-02-01"}}
	h := r329obHeaders(t, d, r329obSpeedReq("fast"))
	if n := r329obTokens(h)["fast-mode-2026-02-01"]; n != 1 {
		t.Fatalf("client fast-mode token duplicated or dropped: count = %d, header = %q", n, h["anthropic-beta"])
	}
}

// TestR329OBControlSpeedAbsentNoFastModeBeta is a positive control that must PASS
// pre-fix and post-fix: no speed in the body means no fast-mode token invented.
func TestR329OBControlSpeedAbsentNoFastModeBeta(t *testing.T) {
	h := r329obHeaders(t, codec.Declarations{}, r329obSpeedReq(""))
	if r329obTokens(h)["fast-mode-2026-02-01"] != 0 {
		t.Fatalf("fast-mode beta invented without speed: %q", h["anthropic-beta"])
	}
}
