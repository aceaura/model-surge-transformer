package gemini_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

type r230GemFC struct {
	Name string         `json:"name"`
	Args map[string]any `json:"args"`
	ID   string         `json:"id"`
}

func runR230GeminiStream(t *testing.T, events []ir.Event) ([]r230GemFC, string, []string) {
	t.Helper()
	ic, ok := codec.Inbound("gemini")
	if !ok {
		t.Fatal("gemini inbound missing")
	}
	enc := ic.NewStreamEncoder(nil)
	var raw [][]byte
	for _, ev := range events {
		fs, err := enc.Encode(ev)
		if err != nil {
			t.Fatalf("Encode(%s): %v", ev.Type, err)
		}
		raw = append(raw, fs...)
	}
	raw = append(raw, enc.Finish()...)

	var fcs []r230GemFC
	finish := ""
	for _, b := range raw {
		for _, line := range strings.Split(string(b), "\n") {
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			var chunk struct {
				Candidates []struct {
					FinishReason string `json:"finishReason"`
					Content      struct {
						Parts []struct {
							FunctionCall *r230GemFC `json:"functionCall"`
						} `json:"parts"`
					} `json:"content"`
				} `json:"candidates"`
			}
			if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
				t.Fatalf("bad Gemini SSE chunk JSON %q: %v", payload, err)
			}
			for _, c := range chunk.Candidates {
				if c.FinishReason != "" {
					finish = c.FinishReason
				}
				for _, p := range c.Content.Parts {
					if p.FunctionCall != nil {
						fcs = append(fcs, *p.FunctionCall)
					}
				}
			}
		}
	}
	var notes []string
	if sn, ok := enc.(codec.StreamNotes); ok {
		notes = sn.Notes()
	}
	return fcs, finish, notes
}

func r230GemCustomEvents(chunks []string) []ir.Event {
	evs := []ir.Event{
		{Type: ir.EvMessageStart, MessageID: "msg_gem_cust1", Model: "gemini-2.5-pro"},
		{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{
			ID: "callPatchAb12Cd34", Name: "apply_patch", Kind: ir.ToolCustom,
		}}},
	}
	for _, c := range chunks {
		evs = append(evs, ir.Event{Type: ir.EvToolInput, Index: 0, Text: c})
	}
	return append(evs,
		ir.Event{Type: ir.EvBlockStop, Index: 0},
		ir.Event{Type: ir.EvMessageDelta, StopReason: ir.StopToolUse, Usage: &ir.Usage{InputTokens: 11, OutputTokens: 19}},
		ir.Event{Type: ir.EvMessageStop},
	)
}

// Gemini functionCall.args is a Struct (JSON object); custom freeform input must
// land in the {"input":...} projection (as non-stream ObjectInput does), not the
// gateway's malformed-argument rescue key _modelsurge_raw_args.
func TestR230XGeminiCustomToolStreamArgsUseInputProjection(t *testing.T) {
	chunks := []string{"*** Begin Patch\n", "*** Update File: x.go\n@@\n-a := \"1\"\n+a := \"2\"\n", "*** End Patch"}
	full := strings.Join(chunks, "")
	fcs, finish, notes := runR230GeminiStream(t, r230GemCustomEvents(chunks))
	if len(fcs) != 1 {
		t.Fatalf("functionCall count = %d, want 1", len(fcs))
	}
	fc := fcs[0]
	if fc.Name != "apply_patch" || fc.ID != "callPatchAb12Cd34" {
		t.Fatalf("functionCall header mismatch: %+v", fc)
	}
	if _, bad := fc.Args[ir.RawArgsKey]; bad {
		t.Fatalf("stream put complete custom tool input into malformed-args rescue key %s: args=%v", ir.RawArgsKey, fc.Args)
	}
	got, ok := fc.Args["input"].(string)
	if !ok || got != full || len(fc.Args) != 1 {
		t.Fatalf("functionCall.args = %v, want {\"input\": %q}", fc.Args, full)
	}
	if finish != "STOP" {
		t.Fatalf("finishReason = %q, want STOP for completed tool call", finish)
	}
	for _, n := range notes {
		if strings.Contains(n, ir.RawArgsKey) {
			t.Fatalf("false malformed-args rewrap note reported for custom tool: %v", notes)
		}
	}
}

// Non-stream parity: stream functionCall.args must equal non-stream EncodeResponse args.
func TestR230XGeminiCustomToolStreamMatchesNonStreamResponse(t *testing.T) {
	inputText := "*** Begin Patch\n*** End Patch\n\"quoted\" \\ backslash"
	resp := &ir.Response{
		ID: "msg_gem_cust2", Model: "gemini-2.5-pro", StopReason: ir.StopToolUse,
		Usage: ir.Usage{InputTokens: 10, OutputTokens: 12},
		Content: []ir.Block{{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{
			ID: "callPatchZz88Yy77", Name: "apply_patch", Kind: ir.ToolCustom,
			InputText: inputText, Input: string(ir.MarshalCustomInput(inputText)),
		}}},
	}
	ic, _ := codec.Inbound("gemini")
	nb, err := ic.EncodeResponse(resp)
	if err != nil {
		t.Fatalf("EncodeResponse: %v", err)
	}
	var nw struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					FunctionCall r230GemFC `json:"functionCall"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(nb, &nw); err != nil {
		t.Fatalf("decode non-stream JSON: %v", err)
	}
	if len(nw.Candidates) != 1 || len(nw.Candidates[0].Content.Parts) != 1 {
		t.Fatalf("unexpected non-stream parts shape: %s", nb)
	}
	wantArgs := nw.Candidates[0].Content.Parts[0].FunctionCall.Args

	fcs, _, _ := runR230GeminiStream(t, ir.ResponseEvents(resp))
	if len(fcs) != 1 {
		t.Fatalf("stream functionCall count = %d, want 1", len(fcs))
	}
	wb, _ := json.Marshal(fcs[0].Args)
	gb, _ := json.Marshal(wantArgs)
	if string(wb) != string(gb) {
		t.Fatalf("stream args %s != non-stream args %s", wb, gb)
	}
}

// Positive control: regular JSON function tool args pass through unchanged and
// produce no custom downgrade or malformed-args notes.
func TestR230XControlGeminiFunctionToolStreamUnchanged(t *testing.T) {
	evs := []ir.Event{
		{Type: ir.EvMessageStart, MessageID: "msg_gem_fn1"},
		{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{
			ID: "callWx9kLm2pQ7", Name: "get_weather",
		}}},
		{Type: ir.EvToolInput, Index: 0, Text: `{"city":`},
		{Type: ir.EvToolInput, Index: 0, Text: `"Tokyo"}`},
		{Type: ir.EvBlockStop, Index: 0},
		{Type: ir.EvMessageDelta, StopReason: ir.StopToolUse},
		{Type: ir.EvMessageStop},
	}
	fcs, finish, notes := runR230GeminiStream(t, evs)
	if len(fcs) != 1 || fcs[0].Args["city"] != "Tokyo" {
		t.Fatalf("function args changed: %+v", fcs)
	}
	if finish != "STOP" {
		t.Fatalf("finish = %q, want STOP", finish)
	}
	for _, n := range notes {
		if strings.Contains(n, ir.RawArgsKey) || strings.Contains(n, "custom tool") {
			t.Fatalf("unexpected note on normal function call: %v", notes)
		}
	}
}
