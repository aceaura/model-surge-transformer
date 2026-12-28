// Placement: backend/codec/gemini/r329oa_fnresponse_output_error_test.go
// Package: gemini_test (external test package; cross-family anthropic import
// would be cycle-free here but external keeps the decode-side contract isolated).
//
// Lane A (R329-W25): gemini functionResponse.response carries BOTH the official
// "output" key (function output) and "error" key (error details, "if any" per
// google-genai types.FunctionResponse.response docstring). The inbound decoder
// must preserve the output body alongside the error flag, not silently drop it.
package gemini_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// r329oaToolResult finds the single tool_result block in a decoded request.
func r329oaToolResult(t *testing.T, req *ir.Request) *ir.ToolResult {
	t.Helper()
	var found *ir.ToolResult
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.Type == ir.BlockToolResult && b.ToolResult != nil {
				if found != nil {
					t.Fatalf("more than one tool_result block")
				}
				found = b.ToolResult
			}
		}
	}
	if found == nil {
		t.Fatalf("no tool_result block decoded")
	}
	return found
}

// r329oaText joins the text blocks of a tool result.
func r329oaText(tr *ir.ToolResult) string {
	var b strings.Builder
	for _, blk := range tr.Content {
		if blk.Type == ir.BlockText {
			b.WriteString(blk.Text)
		}
	}
	return b.String()
}

// r329oaBody builds a gemini request whose functionResponse.response is the given
// raw JSON object, paired with a preceding functionCall so the result is not orphaned.
func r329oaBody(responseJSON string) []byte {
	return []byte(`{"model":"gemini-3-pro","contents":[` +
		`{"role":"user","parts":[{"text":"run the query"}]},` +
		`{"role":"model","parts":[{"functionCall":{"name":"run_query","args":{},"id":"callWx9kLm2pQ7"}}]},` +
		`{"role":"user","parts":[{"functionResponse":{"name":"run_query","id":"callWx9kLm2pQ7","response":` + responseJSON + `}}]}` +
		`]}`)
}

// TestR329OAGeminiFunctionResponseOutputAndErrorBothPreserved is the core bug:
// official semantics let "output" (the function output) coexist with "error"
// (error details, "if any"). The decoder previously returned only the error text
// and silently dropped the output body. Both must survive, with IsError=true.
func TestR329OAGeminiFunctionResponseOutputAndErrorBothPreserved(t *testing.T) {
	req, err := gemini.DecodeRequest(r329oaBody(`{"output":"partial rows: 42","error":"timeout after partial results"}`))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	tr := r329oaToolResult(t, req)
	if !tr.IsError {
		t.Fatalf("IsError = false, want true (error key present)")
	}
	got := r329oaText(tr)
	if !strings.Contains(got, "partial rows: 42") {
		t.Fatalf("output body dropped: tool result text = %q, want it to contain the output %q", got, "partial rows: 42")
	}
	if !strings.Contains(got, "timeout after partial results") {
		t.Fatalf("error detail dropped: tool result text = %q", got)
	}
}

// TestR329OAGeminiFunctionResponseOutputAndErrorReachesAnthropic checks the
// cross-family consequence: routed to anthropic the tool_result must keep
// is_error=true AND the output body, not just the error string.
func TestR329OAGeminiFunctionResponseOutputAndErrorReachesAnthropic(t *testing.T) {
	req, err := gemini.DecodeRequest(r329oaBody(`{"output":"partial rows: 42","error":"timeout after partial results"}`))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	oc, ok := codec.Outbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("anthropic outbound not registered")
	}
	body, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("anthropic EncodeRequest: %v", err)
	}
	s := string(body)
	if !strings.Contains(s, `"is_error":true`) {
		t.Fatalf("anthropic tool_result lost is_error: %s", s)
	}
	if !strings.Contains(s, "partial rows: 42") {
		t.Fatalf("anthropic tool_result dropped the output body: %s", s)
	}
}

// TestR329OAControlGeminiFunctionResponseOutputOnly is a positive control that
// must PASS pre-fix: a success response with only the output key decodes with
// IsError=false and the output text intact.
func TestR329OAControlGeminiFunctionResponseOutputOnly(t *testing.T) {
	req, err := gemini.DecodeRequest(r329oaBody(`{"output":"all rows: 100"}`))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	tr := r329oaToolResult(t, req)
	if tr.IsError {
		t.Fatalf("IsError = true for a success response")
	}
	if got := r329oaText(tr); got != "all rows: 100" {
		t.Fatalf("output text = %q, want %q", got, "all rows: 100")
	}
}

// TestR329OAControlGeminiFunctionResponseErrorOnly is a second positive control
// that must PASS pre-fix: an error-only response keeps IsError=true and the error
// text (the pre-fix behavior for the error-only case is already correct).
func TestR329OAControlGeminiFunctionResponseErrorOnly(t *testing.T) {
	req, err := gemini.DecodeRequest(r329oaBody(`{"error":"connection refused"}`))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	tr := r329oaToolResult(t, req)
	if !tr.IsError {
		t.Fatalf("IsError = false for an error response")
	}
	if got := r329oaText(tr); got != "connection refused" {
		t.Fatalf("error text = %q, want %q", got, "connection refused")
	}
}
