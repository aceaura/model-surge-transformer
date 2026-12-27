package anthropic_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/bridge"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestAnthropicNonStreamToolMissingNameGetsFallbackAfterPromotion(t *testing.T) {
	oc, ok := codec.Outbound("anthropic")
	if !ok {
		t.Fatal("anthropic outbound missing")
	}
	icA, _ := codec.Inbound("anthropic")
	icC, _ := codec.Inbound("chat_completions")

	body := []byte(`{"id":"msg_ns1","type":"message","role":"assistant","model":"claude-3","stop_reason":"tool_use","content":[{"type":"tool_use","id":"toolu_1","input":{"city":"SF"}}],"usage":{"input_tokens":10,"output_tokens":5}}`)
	r, err := oc.DecodeResponse(body)
	if err != nil {
		t.Fatalf("DecodeResponse: %v", err)
	}
	if len(r.Content) != 1 || r.Content[0].ToolUse == nil {
		t.Fatalf("expected 1 tool_use block, got %+v", r.Content)
	}
	tu := r.Content[0].ToolUse
	if tu.Name != "unknown_tool" {
		t.Errorf("nonstream missing tool_use name = %q, want unknown_tool", tu.Name)
	}
	if tu.ID != "toolu_1" {
		t.Errorf("explicit tool_use id = %q, want toolu_1", tu.ID)
	}
	if r.StopReason != ir.StopToolUse {
		t.Errorf("stop_reason = %q, want tool_use", r.StopReason)
	}

	ab, err := icA.EncodeResponse(r)
	if err != nil {
		t.Fatal(err)
	}
	var am map[string]any
	if err := json.Unmarshal(ab, &am); err != nil {
		t.Fatal(err)
	}
	ablocks, _ := am["content"].([]any)
	ab0, _ := ablocks[0].(map[string]any)
	if ab0["name"] != "unknown_tool" {
		t.Errorf("anthropic nonstream tool_use name = %v, want unknown_tool; raw=%s", ab0["name"], ab)
	}

	cb, err := icC.EncodeResponse(r)
	if err != nil {
		t.Fatal(err)
	}
	var cm map[string]any
	if err := json.Unmarshal(cb, &cm); err != nil {
		t.Fatal(err)
	}
	choices, _ := cm["choices"].([]any)
	ch0, _ := choices[0].(map[string]any)
	msg, _ := ch0["message"].(map[string]any)
	tcs, _ := msg["tool_calls"].([]any)
	tc0, _ := tcs[0].(map[string]any)
	fn, _ := tc0["function"].(map[string]any)
	if fn["name"] != "unknown_tool" {
		t.Errorf("chat nonstream function.name = %v, want unknown_tool; raw=%s", fn["name"], cb)
	}

	// Lock guard: empty-string name with end_turn must NOT be promoted to tool_use.
	noName := []byte(`{"id":"msg_nn","type":"message","role":"assistant","model":"claude-test","content":[{"type":"tool_use","id":"toolu_1","name":"","input":{}}],"stop_reason":"end_turn"}`)
	r2, err := oc.DecodeResponse(noName)
	if err != nil {
		t.Fatal(err)
	}
	if r2.StopReason != ir.StopEndTurn {
		t.Errorf("nameless end_turn tool_use promoted to %q, want end_turn", r2.StopReason)
	}
}

func TestAnthropicStreamToolBlockMissingIDAndNameNormalized(t *testing.T) {
	oc, ok := codec.Outbound("anthropic")
	if !ok {
		t.Fatal("anthropic outbound missing")
	}
	icA, _ := codec.Inbound("anthropic")
	icC, _ := codec.Inbound("chat_completions")

	cases := []struct {
		name  string
		block string
	}{
		{"missing_name", `{"type":"tool_use","id":"toolu_1","input":{}}`},
		{"missing_id", `{"type":"tool_use","name":"get_weather","input":{}}`},
		{"missing_both", `{"type":"tool_use","input":{}}`},
		{"explicit_control", `{"type":"tool_use","id":"toolu_keep","name":"get_weather","input":{}}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			frames := []string{
				"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_s1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"claude-3\",\"content\":[],\"usage\":{\"input_tokens\":10,\"output_tokens\":1}}}",
				"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":" + tc.block + "}",
				"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}",
				"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\"},\"usage\":{\"output_tokens\":5}}",
				"event: message_stop\ndata: {\"type\":\"message_stop\"}",
			}

			// Raw IR check via NewStreamDecoder.
			dec := oc.NewStreamDecoder()
			var starts []*ir.ToolUse
			for _, f := range frames {
				parts := strings.SplitN(f, "\n", 2)
				evName := strings.TrimPrefix(parts[0], "event: ")
				data := strings.TrimPrefix(parts[1], "data: ")
				evs, err := dec.Feed(evName, data)
				if err != nil {
					t.Fatalf("Feed: %v", err)
				}
				for _, ev := range evs {
					if ev.Type == ir.EvBlockStart && ev.Block != nil && ev.Block.ToolUse != nil {
						starts = append(starts, ev.Block.ToolUse)
					}
				}
			}
			dec.Finish()
			if len(starts) != 1 {
				t.Fatalf("expected 1 tool start event, got %d", len(starts))
			}
			if starts[0].ID == "" || starts[0].Name == "" {
				t.Errorf("IR tool start has empty id/name: id=%q name=%q", starts[0].ID, starts[0].Name)
			}
			if tc.name == "explicit_control" && (starts[0].ID != "toolu_keep" || starts[0].Name != "get_weather") {
				t.Errorf("explicit tool header overwritten: id=%q name=%q", starts[0].ID, starts[0].Name)
			}

			// Anthropic re-encode via bridge.
			brA := bridge.New(oc.NewStreamDecoder(), icA.NewStreamEncoder(nil))
			var aOut []string
			for _, f := range frames {
				parts := strings.SplitN(f, "\n", 2)
				evName := strings.TrimPrefix(parts[0], "event: ")
				data := strings.TrimPrefix(parts[1], "data: ")
				b, err := brA.Feed(evName, data)
				if err != nil {
					t.Fatalf("bridge A Feed: %v", err)
				}
				for _, line := range b {
					aOut = append(aOut, string(line))
				}
			}
			for _, line := range brA.Finish() {
				aOut = append(aOut, string(line))
			}
			aJoined := strings.Join(aOut, "\n")
			if strings.Contains(aJoined, `"id":""`) || strings.Contains(aJoined, `"name":""`) {
				t.Errorf("anthropic stream emitted empty id/name:\n%s", aJoined)
			}

			// Chat re-encode via bridge.
			brC := bridge.New(oc.NewStreamDecoder(), icC.NewStreamEncoder(nil))
			var cOut []string
			for _, f := range frames {
				parts := strings.SplitN(f, "\n", 2)
				evName := strings.TrimPrefix(parts[0], "event: ")
				data := strings.TrimPrefix(parts[1], "data: ")
				b, err := brC.Feed(evName, data)
				if err != nil {
					t.Fatalf("bridge C Feed: %v", err)
				}
				for _, line := range b {
					cOut = append(cOut, string(line))
				}
			}
			for _, line := range brC.Finish() {
				cOut = append(cOut, string(line))
			}
			cJoined := strings.Join(cOut, "\n")
			if tc.name != "explicit_control" && strings.Contains(cJoined, `"function":{}`) {
				t.Errorf("chat stream tool header has empty function object:\n%s", cJoined)
			}
		})
	}

	// Multiple tool blocks missing id in one stream must get distinct non-empty ids.
	dec := oc.NewStreamDecoder()
	frames := []string{
		`{"type":"message_start","message":{"id":"msg_multi","type":"message","role":"assistant","model":"claude-3","content":[],"usage":{"input_tokens":1,"output_tokens":1}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","input":{}}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","input":{}}}`,
		`{"type":"content_block_stop","index":1}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":5}}`,
		`{"type":"message_stop"}`,
	}
	ids := map[string]bool{}
	for i, data := range frames {
		evName := []string{"message_start", "content_block_start", "content_block_stop", "content_block_start", "content_block_stop", "message_delta", "message_stop"}[i]
		evs, err := dec.Feed(evName, data)
		if err != nil {
			t.Fatalf("multi Feed: %v", err)
		}
		for _, ev := range evs {
			if ev.Type == ir.EvBlockStart && ev.Block != nil && ev.Block.ToolUse != nil {
				id := ev.Block.ToolUse.ID
				if id == "" || ids[id] {
					t.Errorf("duplicate or empty synthesized tool id %q", id)
				}
				ids[id] = true
			}
		}
	}
	dec.Finish()
	if len(ids) != 2 {
		t.Errorf("expected 2 distinct synthesized ids, got %v", ids)
	}
}
