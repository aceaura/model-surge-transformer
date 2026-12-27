package responses

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

type decodedStreamFrame struct {
	Type    string
	Raw     map[string]json.RawMessage
	DataStr string
}

func decodeAllStreamFrames(t *testing.T, sse [][]byte) []decodedStreamFrame {
	t.Helper()
	var out []decodedStreamFrame
	for _, chunk := range sse {
		for _, line := range strings.Split(string(chunk), "\n") {
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			payload := strings.TrimSpace(line[len("data:"):])
			var m map[string]json.RawMessage
			if err := json.Unmarshal([]byte(payload), &m); err != nil {
				t.Fatalf("invalid frame JSON %q: %v", payload, err)
			}
			var typ string
			_ = json.Unmarshal(m["type"], &typ)
			out = append(out, decodedStreamFrame{Type: typ, Raw: m, DataStr: payload})
		}
	}
	return out
}

func rawString(t *testing.T, m map[string]json.RawMessage, key string) string {
	t.Helper()
	v, ok := m[key]
	if !ok {
		t.Fatalf("missing required key %q in %v", key, m)
	}
	var s string
	if err := json.Unmarshal(v, &s); err != nil {
		t.Fatalf("key %q not string (%s): %v", key, v, err)
	}
	return s
}

func TestResponsesStreamRequiredFieldsOfficialModel(t *testing.T) {
	runStream := func() ([]decodedStreamFrame, map[string]string) {
		e := newStreamEncoder()
		e.created = 1700000000
		events := []ir.Event{
			{Type: ir.EvMessageStart, Model: "gpt-test"},
			// 外族/上游没给 ItemID，且索引稀疏跳跃；首块索引也不是 0。
			{Type: ir.EvBlockStart, Index: 4, Block: &ir.Block{Type: ir.BlockText}},
			{Type: ir.EvTextDelta, Index: 4, Text: ""},
			{Type: ir.EvBlockStop, Index: 4},
			{Type: ir.EvBlockStart, Index: 9, Block: &ir.Block{Type: ir.BlockThinking}},
			{Type: ir.EvThinkingDelta, Index: 9, Text: ""},
			{Type: ir.EvBlockStop, Index: 9},
			{Type: ir.EvBlockStart, Index: 15, Block: &ir.Block{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{Name: "search"}}},
			{Type: ir.EvToolInput, Index: 15, Text: ""},
			{Type: ir.EvBlockStop, Index: 15},
			{Type: ir.EvMessageDelta, StopReason: ir.StopToolUse},
			{Type: ir.EvMessageStop},
		}
		var chunks [][]byte
		for _, ev := range events {
			out, err := e.Encode(ev)
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			chunks = append(chunks, out...)
		}
		return decodeAllStreamFrames(t, chunks), nil
	}

	frames, _ := runStream()
	itemIDForIndex := map[string]string{}
	callIDSeen := ""
	wantPrefixByIndex := map[string]string{"0": "msg_", "1": "rs_", "2": "fc_"}

	for i, f := range frames {
		// sequence_number 必须从 0 严格递增 1，0 也不得缺席。
		seqRaw, ok := f.Raw["sequence_number"]
		if !ok {
			t.Fatalf("frame %d missing sequence_number", i)
		}
		var seq int
		_ = json.Unmarshal(seqRaw, &seq)
		if seq != i {
			t.Fatalf("sequence_number = %d at frame %d, want strict %d", seq, i, i)
		}

		switch f.Type {
		case evOutputItemAdded:
			var idx int
			if err := json.Unmarshal(f.Raw["output_index"], &idx); err != nil {
				t.Fatalf("output_item.added missing output_index: %v", err)
			}
			var item map[string]json.RawMessage
			if err := json.Unmarshal(f.Raw["item"], &item); err != nil {
				t.Fatal(err)
			}
			id := rawString(t, item, "id")
			if id == "" || !strings.HasPrefix(id, wantPrefixByIndex[fmt.Sprint(idx)]) {
				t.Fatalf("output_index %d item.id = %q, want prefix %s", idx, id, wantPrefixByIndex[fmt.Sprint(idx)])
			}
			key := fmt.Sprint(idx)
			if prev, ok := itemIDForIndex[key]; ok && prev != id {
				t.Fatalf("duplicate added for output_index %s", key)
			}
			itemIDForIndex[key] = id

			switch typ := rawString(t, item, "type"); typ {
			case itemMessage:
				rawString(t, item, "status")
				rawString(t, item, "role")
				if string(item["content"]) != "[]" && !strings.HasPrefix(string(item["content"]), "[") {
					t.Fatalf("message content must be array, got %s", item["content"])
				}
			case itemReasoning:
				if _, ok := item["summary"]; !ok || string(item["summary"]) == "null" {
					t.Fatalf("reasoning summary must be non-null array: %s", f.DataStr)
				}
			case itemFunctionCall:
				cid := rawString(t, item, "call_id")
				if cid == "" {
					t.Fatalf("function_call call_id must be non-empty")
				}
				callIDSeen = cid
				rawString(t, item, "arguments")
			}
		case evContentPartAdded, evContentPartDone:
			itemID := rawString(t, f.Raw, "item_id")
			if itemID == "" {
				t.Fatalf("%s empty item_id", f.Type)
			}
			if _, ok := f.Raw["content_index"]; !ok {
				t.Fatalf("%s missing content_index: %s", f.Type, f.DataStr)
			}
			var part map[string]json.RawMessage
			_ = json.Unmarshal(f.Raw["part"], &part)
			pt := rawString(t, part, "type")
			if pt == partOutputText {
				rawString(t, part, "text")
				var anns []any
				if err := json.Unmarshal(part["annotations"], &anns); err != nil || anns == nil {
					t.Fatalf("%s output_text.annotations must be non-null array: %s", f.Type, string(part["annotations"]))
				}
			}
		case evOutputTextDelta:
			rawString(t, f.Raw, "delta")
			if rawString(t, f.Raw, "item_id") == "" {
				t.Fatal("output_text.delta empty item_id")
			}
			var lp []any
			if err := json.Unmarshal(f.Raw["logprobs"], &lp); err != nil || lp == nil {
				t.Fatalf("output_text.delta logprobs must be non-null array: %s", f.DataStr)
			}
		case evOutputTextDone:
			rawString(t, f.Raw, "text")
			var lp []any
			if err := json.Unmarshal(f.Raw["logprobs"], &lp); err != nil || lp == nil {
				t.Fatalf("output_text.done logprobs must be non-null array")
			}
		case evReasoningSummaryText, evCustomToolInputDelta, evFunctionArgsDelta:
			rawString(t, f.Raw, "delta")
			if rawString(t, f.Raw, "item_id") == "" {
				t.Fatalf("%s empty item_id", f.Type)
			}
		case evReasoningSummaryTextDone:
			rawString(t, f.Raw, "text")
		case evFunctionArgsDone:
			rawString(t, f.Raw, "arguments")
			if _, hasInput := f.Raw["input"]; hasInput {
				t.Fatalf("function args done must not carry input: %s", f.DataStr)
			}
		case evCustomToolInputDone:
			rawString(t, f.Raw, "input")
		}
	}

	// done / completed 的 id 必须与 added 完全一致（官方 _compatible_output_id 铁律）。
	var completed map[string]json.RawMessage
	for _, f := range frames {
		switch f.Type {
		case evOutputItemDone:
			var item map[string]json.RawMessage
			_ = json.Unmarshal(f.Raw["item"], &item)
			// item.wire 不直接带 output_index 字段在 item 内，从帧取。
			var idx int
			_ = json.Unmarshal(f.Raw["output_index"], &idx)
			id := rawString(t, item, "id")
			if id != itemIDForIndex[fmt.Sprint(idx)] {
				t.Fatalf("output_item.done id %q != added id %q", id, itemIDForIndex[fmt.Sprint(idx)])
			}
		case evCompleted:
			completed = f.Raw
		}
	}
	if completed == nil {
		t.Fatal("no response.completed frame")
	}
	var resp map[string]json.RawMessage
	_ = json.Unmarshal(completed["response"], &resp)
	for _, key := range []string{"id", "created_at", "model", "object", "output", "parallel_tool_calls", "tool_choice", "tools"} {
		if _, ok := resp[key]; !ok {
			t.Fatalf("response.completed response missing required %q: %s", key, resp)
		}
	}
	var outItems []map[string]json.RawMessage
	if err := json.Unmarshal(resp["output"], &outItems); err != nil || outItems == nil {
		t.Fatalf("output must be array: %v", err)
	}
	if len(outItems) != 3 {
		t.Fatalf("completed output len = %d, want 3", len(outItems))
	}
	for idx, item := range outItems {
		id := rawString(t, item, "id")
		if id != itemIDForIndex[fmt.Sprint(idx)] {
			t.Fatalf("completed output[%d].id %q != added id %q", idx, id, itemIDForIndex[fmt.Sprint(idx)])
		}
		if rawString(t, item, "type") == itemReasoning {
			var summary []map[string]json.RawMessage
			if err := json.Unmarshal(item["summary"], &summary); err != nil || summary == nil {
				t.Fatalf("reasoning summary must be non-null array, got %s", item["summary"])
			}
		}
	}
	var usage map[string]json.RawMessage
	if err := json.Unmarshal(resp["usage"], &usage); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"input_tokens", "output_tokens", "total_tokens", "input_tokens_details", "output_tokens_details"} {
		if _, ok := usage[k]; !ok {
			t.Fatalf("usage missing required %q: %s", k, resp["usage"])
		}
	}
	if callIDSeen == "" {
		t.Fatal("expected non-empty synthesized call_id")
	}

	// 同一输入重放合成 ID 确定性一致。
	frames2, _ := runStream()
	if len(frames2) != len(frames) {
		t.Fatal("frame count differs on replay")
	}
	for i := range frames {
		if frames[i].DataStr != frames2[i].DataStr {
			t.Fatalf("frame %d differs on replay:\n%s\nvs\n%s", i, frames[i].DataStr, frames2[i].DataStr)
		}
	}
}

func TestResponsesNonStreamRequiredFieldsOfficialModel(t *testing.T) {
	resp := &ir.Response{
		ID: "resp_fixed", Model: "gpt-test", Created: 1700000000, StopReason: ir.StopEndTurn,
		Content: []ir.Block{
			{Type: ir.BlockText, Text: ""},
			{Type: ir.BlockThinking, Thinking: &ir.Thinking{}},
			{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{Name: "f", Input: ""}},
		},
	}
	body, err := EncodeResponse(resp)
	if err != nil {
		t.Fatal(err)
	}
	body2, err := EncodeResponse(resp)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != string(body2) {
		t.Fatalf("EncodeResponse not deterministic:\n%s\nvs\n%s", body, body2)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"id", "created_at", "model", "object", "output", "parallel_tool_calls", "tool_choice", "tools", "usage"} {
		if _, ok := obj[k]; !ok {
			t.Fatalf("non-stream Response missing %q: %s", k, body)
		}
	}
	var items []map[string]json.RawMessage
	_ = json.Unmarshal(obj["output"], &items)
	seenID := map[string]bool{}
	for _, it := range items {
		id := rawString(t, it, "id")
		if seenID[id] {
			t.Fatalf("duplicate synthesized item id %q", id)
		}
		seenID[id] = true
		switch rawString(t, it, "type") {
		case itemMessage:
			var parts []map[string]json.RawMessage
			if err := json.Unmarshal(it["content"], &parts); err != nil || parts == nil {
				t.Fatalf("content must be non-null array")
			}
			for _, p := range parts {
				if rawString(t, p, "type") == partOutputText {
					rawString(t, p, "text")
					if string(p["annotations"]) == "null" {
						t.Fatal("annotations must not be null")
					}
				}
			}
		case itemReasoning:
			if string(it["summary"]) == "null" || string(it["summary"]) == "" {
				t.Fatalf("reasoning summary must be [] not null/missing: %s", it["summary"])
			}
		case itemFunctionCall:
			if rawString(t, it, "call_id") == "" {
				t.Fatal("tool call_id must be non-empty")
			}
			rawString(t, it, "arguments")
		}
	}
}
