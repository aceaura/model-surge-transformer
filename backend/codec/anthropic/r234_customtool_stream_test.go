package anthropic_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

type r230SSEFrame struct {
	Event string
	Data  map[string]any
}

func runR230AnthropicStream(t *testing.T, events []ir.Event) ([]r230SSEFrame, []string) {
	t.Helper()
	ic, ok := codec.Inbound("anthropic")
	if !ok {
		t.Fatal("anthropic inbound missing")
	}
	enc := ic.NewStreamEncoder(nil)
	var raw [][]byte
	for _, ev := range events {
		fs, err := enc.Encode(ev)
		if err != nil {
			t.Fatalf("Encode(%s) error: %v", ev.Type, err)
		}
		raw = append(raw, fs...)
	}
	raw = append(raw, enc.Finish()...)

	var frames []r230SSEFrame
	for _, b := range raw {
		text := string(b)
		evName, dataLine := "", ""
		for _, line := range strings.Split(text, "\n") {
			if strings.HasPrefix(line, "event:") {
				evName = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			}
			if strings.HasPrefix(line, "data:") {
				dataLine = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			}
		}
		if dataLine == "" {
			continue
		}
		m := map[string]any{}
		if err := json.Unmarshal([]byte(dataLine), &m); err != nil {
			t.Fatalf("bad SSE JSON data %q: %v", dataLine, err)
		}
		frames = append(frames, r230SSEFrame{Event: evName, Data: m})
	}
	var notes []string
	if sn, ok := enc.(codec.StreamNotes); ok {
		notes = sn.Notes()
	}
	return frames, notes
}

func collectR230ToolStream(frames []r230SSEFrame) (toolID, toolName string, partials []string, stopReason string, closedBeforeDelta bool) {
	blockIndex := -1.0
	toolClosed := false
	for _, f := range frames {
		switch f.Event {
		case "content_block_start":
			idx, _ := f.Data["index"].(float64)
			cb, _ := f.Data["content_block"].(map[string]any)
			if cb != nil && cb["type"] == "tool_use" && blockIndex == -1 {
				blockIndex = idx
				toolID, _ = cb["id"].(string)
				toolName, _ = cb["name"].(string)
			}
		case "content_block_delta":
			idx, _ := f.Data["index"].(float64)
			d, _ := f.Data["delta"].(map[string]any)
			if idx == blockIndex && d != nil && d["type"] == "input_json_delta" {
				pj, _ := d["partial_json"].(string)
				partials = append(partials, pj)
			}
		case "content_block_stop":
			idx, _ := f.Data["index"].(float64)
			if idx == blockIndex {
				toolClosed = true
			}
		case "message_delta":
			if toolClosed {
				closedBeforeDelta = true
			}
			d, _ := f.Data["delta"].(map[string]any)
			if sr, ok := d["stop_reason"].(string); ok {
				stopReason = sr
			}
		}
	}
	return
}

func r230AnthropicCustomEvents(inputChunks []string) []ir.Event {
	evs := []ir.Event{{
		Type: ir.EvMessageStart, MessageID: "msg_R230xCustom1", Model: "gpt-5.2",
	}}
	evs = append(evs, ir.Event{
		Type: ir.EvBlockStart, Index: 0,
		Block: &ir.Block{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{
			ID: "callCustomWx9kLm2p", Name: "apply_patch", Kind: ir.ToolCustom,
		}},
	})
	for _, c := range inputChunks {
		evs = append(evs, ir.Event{Type: ir.EvToolInput, Index: 0, Text: c})
	}
	evs = append(evs,
		ir.Event{Type: ir.EvBlockStop, Index: 0},
		ir.Event{Type: ir.EvMessageDelta, StopReason: ir.StopToolUse, Usage: &ir.Usage{InputTokens: 20, OutputTokens: 35}},
		ir.Event{Type: ir.EvMessageStop},
	)
	return evs
}

// Custom tool freeform input must be wrapped in the documented {"input":...} JSON
// projection inside partial_json fragments, never emitted as raw non-JSON text
// (Anthropic partial_json is concatenated and parsed as a JSON object by clients).
func TestR230XAnthropicCustomToolStreamEmitsValidJSONProjection(t *testing.T) {
	chunks := []string{
		"*** Begin Patch\n*** Update File: a.txt\n-old \"x\"",
		" and unicode 你好",
		" + backslash \\ path\n+new line\n*** End Patch",
	}
	full := strings.Join(chunks, "")
	frames, _ := runR230AnthropicStream(t, r230AnthropicCustomEvents(chunks))
	id, name, partials, _, closedOK := collectR230ToolStream(frames)
	if id != "callCustomWx9kLm2p" || name != "apply_patch" {
		t.Fatalf("tool header mismatch: id=%q name=%q", id, name)
	}
	if !closedOK {
		t.Fatalf("tool block must be closed before message_delta")
	}
	joined := strings.Join(partials, "")
	var obj map[string]any
	if err := json.Unmarshal([]byte(joined), &obj); err != nil {
		t.Fatalf("concatenated partial_json is not valid JSON (breaks Anthropic client input_json parsing): err=%v partial_json=%q", err, joined)
	}
	gotInput, ok := obj["input"].(string)
	if !ok || gotInput != full {
		t.Fatalf("projection input = %#v, want exact freeform text %q (full obj=%v)", obj["input"], full, obj)
	}
}

// Non-stream parity + stop reason: non-stream EncodeResponse produces
// input={"input":...} and stop_reason=tool_use. Stream must agree on both and
// must NOT report false malformed-argument rewrap notes.
func TestR230XAnthropicCustomToolStreamMatchesNonStreamAndStopReason(t *testing.T) {
	inputText := "*** Begin Patch\n*** Add File: b.md\n+hello \"world\"\n*** End Patch"
	resp := &ir.Response{
		ID: "msg_R230xCustom2", Model: "gpt-5.2", StopReason: ir.StopToolUse,
		Usage: ir.Usage{InputTokens: 18, OutputTokens: 22},
		Content: []ir.Block{{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{
			ID: "callPatchLm4pQ8zR", Name: "apply_patch", Kind: ir.ToolCustom,
			InputText: inputText, Input: string(ir.MarshalCustomInput(inputText)),
		}}},
	}
	ic, _ := codec.Inbound("anthropic")
	nb, err := ic.EncodeResponse(resp)
	if err != nil {
		t.Fatalf("EncodeResponse: %v", err)
	}
	var nw struct {
		StopReason string `json:"stop_reason"`
		Content    []struct {
			Input map[string]any `json:"input"`
		} `json:"content"`
	}
	if err := json.Unmarshal(nb, &nw); err != nil {
		t.Fatalf("decode non-stream body: %v", err)
	}

	frames, notes := runR230AnthropicStream(t, ir.ResponseEvents(resp))
	_, _, partials, stopReason, closedOK := collectR230ToolStream(frames)
	if !closedOK {
		t.Fatalf("expected tool block closed before message_delta")
	}
	joined := strings.Join(partials, "")
	var in map[string]any
	if err := json.Unmarshal([]byte(joined), &in); err != nil {
		t.Fatalf("stream partial_json concat not valid JSON: %v (%q)", err, joined)
	}
	if len(nw.Content) != 1 || in["input"] != nw.Content[0].Input["input"] || in["input"] != inputText {
		t.Fatalf("stream input %v != non-stream input %v (want wrapped freeform text)", in, nw.Content[0].Input)
	}
	if nw.StopReason != "tool_use" || stopReason != nw.StopReason {
		t.Fatalf("stream stop_reason = %q, want %q (valid custom tool input must not be misreported as max_tokens truncation)", stopReason, nw.StopReason)
	}
	for _, n := range notes {
		if strings.Contains(n, "passed through") || strings.Contains(n, "not a valid JSON object") {
			t.Fatalf("unexpected malformed-args note on valid custom tool input: %v", notes)
		}
	}
}

// Positive control: ordinary function tool JSON input streams unchanged as
// partial_json fragments and keeps stop_reason=tool_use.
func TestR230XControlAnthropicFunctionToolStreamUnchanged(t *testing.T) {
	evs := []ir.Event{
		{Type: ir.EvMessageStart, MessageID: "msg_R230xFn1", Model: "claude-sonnet-4-5"},
		{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{
			ID: "toolu_01WxYzAbCd", Name: "get_weather",
		}}},
		{Type: ir.EvToolInput, Index: 0, Text: `{"city":`},
		{Type: ir.EvToolInput, Index: 0, Text: `"Paris"}`},
		{Type: ir.EvBlockStop, Index: 0},
		{Type: ir.EvMessageDelta, StopReason: ir.StopToolUse},
		{Type: ir.EvMessageStop},
	}
	frames, notes := runR230AnthropicStream(t, evs)
	id, _, partials, sr, closedOK := collectR230ToolStream(frames)
	if id != "toolu_01WxYzAbCd" || !closedOK || sr != "tool_use" {
		t.Fatalf("unexpected control stream lifecycle: id=%q sr=%q closedOK=%v", id, sr, closedOK)
	}
	if strings.Join(partials, "") != `{"city":"Paris"}` {
		t.Fatalf("function partial_json altered: %q", strings.Join(partials, ""))
	}
	for _, n := range notes {
		if strings.Contains(n, "not a valid JSON object") {
			t.Fatalf("unexpected malformed note on valid function args: %v", notes)
		}
	}
}
