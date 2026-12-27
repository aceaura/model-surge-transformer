package transformer_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	transformer "github.com/aceaura/model-surge-transformer/backend"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func anthSseFrames(payloads []string) string {
	var b strings.Builder
	for _, p := range payloads {
		b.WriteString("data: " + p + "\n\n")
	}
	return b.String()
}

func TestR44NewBridgeRestoresRenamedToolNamesBothProtocols(t *testing.T) {
	tr, err := transformer.New()
	if err != nil {
		t.Fatal(err)
	}
	origReq := &ir.Request{
		Model: "m",
		Messages: []ir.Message{{
			Role:    ir.RoleUser,
			Content: []ir.Block{{Type: ir.BlockText, Text: "weather please"}},
		}},
		Tools: []ir.Tool{
			{Name: "weather.get", Schema: `{"type":"object"}`},
			{Name: "weather_get", Schema: `{"type":"object"}`},
		},
	}
	// 通过真实出站 EncodeRequest 拿到实际清洗后的 wire 名。
	oc, _ := codec.Outbound("anthropic")
	body, _, err := oc.(codec.LossyEncoder).EncodeRequestLossy(origReq)
	if err != nil {
		t.Fatal(err)
	}
	var bm map[string]any
	if err := json.Unmarshal(body, &bm); err != nil {
		t.Fatal(err)
	}
	wireName := ""
	for _, raw := range bm["tools"].([]any) {
		nm := raw.(map[string]any)["name"].(string)
		if nm != "weather_get" {
			wireName = nm
		}
	}
	if wireName == "" || !strings.Contains(wireName, "weather_get") {
		t.Fatalf("expected sanitized wire name for weather.get, got %q (tools=%v)", wireName, bm["tools"])
	}

	upstream := anthSseFrames([]string{
		`{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"m","content":[],"stop_reason":null,"usage":{"input_tokens":5,"output_tokens":1}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_1","name":"` + wireName + `","input":{}}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"city\":\"Paris\"}"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":8}}`,
		`{"type":"message_stop"}`,
	})

	for _, clientProto := range []string{"anthropic", "chat_completions"} {
		s, err := tr.NewBridge(clientProto, "anthropic", origReq)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		sc := codec.NewFrameScanner(strings.NewReader(upstream))
		for sc.Scan() {
			f := sc.Frame()
			bs, err := s.Feed(f.Event, f.Data)
			if err != nil {
				t.Fatalf("feed (%s): %v", clientProto, err)
			}
			for _, b := range bs {
				out.Write(b)
			}
		}
		for _, b := range s.Finish() {
			out.Write(b)
		}
		got := out.String()
		if strings.Contains(got, wireName) || !strings.Contains(got, "weather.get") {
			t.Fatalf("%s bridge did not restore original tool name:\n%s", clientProto, got)
		}
	}

	// 非流式还原路径。
	resp := &ir.Response{Content: []ir.Block{
		{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "toolu_1", Name: wireName, Input: `{"city":"Paris"}`}},
	}}
	if n := tr.RestoreResponseToolNames(resp, origReq, "anthropic"); n != 1 {
		t.Fatalf("RestoreResponseToolNames count = %d", n)
	}
	if resp.Content[0].ToolUse.Name != "weather.get" {
		t.Fatalf("restored response tool name = %q", resp.Content[0].ToolUse.Name)
	}
}
