package transformer_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	transformer "github.com/aceaura/model-surge-transformer/backend"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR46PauseTurnCrossFamilyMapping(t *testing.T) {
	ocA, _ := codec.Outbound("anthropic")
	icChat, _ := codec.Inbound("chat_completions")
	icResp, _ := codec.Inbound("responses")

	respBody := `{"id":"msg_p","type":"message","role":"assistant","model":"m","content":[{"type":"text","text":"partial"}],"stop_reason":"pause_turn","stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":5}}`
	irResp, err := ocA.DecodeResponse([]byte(respBody))
	if err != nil {
		t.Fatal(err)
	}
	if irResp.StopReason != ir.StopPauseTurn {
		t.Fatalf("decoded stop reason = %q", irResp.StopReason)
	}
	chatBody, err := icChat.EncodeResponse(irResp)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(chatBody), `"finish_reason":"stop"`) {
		t.Fatalf("chat pause_turn must map to stop, got %s", chatBody)
	}
	respOut, err := icResp.EncodeResponse(irResp)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(respOut), `"status":"incomplete"`) || strings.Contains(string(respOut), `"reason":"max_output_tokens"`) {
		t.Fatalf("responses pause_turn must be incomplete without fabricated reason, got %s", respOut)
	}

	// 流式桥：anthropic pause_turn -> chat_completions SSE / responses SSE。
	tr, err := transformer.New()
	if err != nil {
		t.Fatal(err)
	}
	sse := "data: " + `{"type":"message_start","message":{"id":"msg_p","type":"message","role":"assistant","model":"m","content":[],"stop_reason":null,"usage":{"input_tokens":10,"output_tokens":1}}}` + "\n\n" +
		"data: " + `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}` + "\n\n" +
		"data: " + `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial"}}` + "\n\n" +
		"data: " + `{"type":"content_block_stop","index":0}` + "\n\n" +
		"data: " + `{"type":"message_delta","delta":{"stop_reason":"pause_turn","stop_sequence":null},"usage":{"output_tokens":5}}` + "\n\n" +
		"data: " + `{"type":"message_stop"}` + "\n\n"

	for _, clientProto := range []string{"chat_completions", "responses"} {
		s, err := tr.NewBridge(clientProto, "anthropic", &ir.Request{Model: "m"})
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		sc := codec.NewFrameScanner(strings.NewReader(sse))
		for sc.Scan() {
			f := sc.Frame()
			bs, err := s.Feed(f.Event, f.Data)
			if err != nil {
				t.Fatal(err)
			}
			for _, b := range bs {
				buf.Write(b)
			}
		}
		for _, b := range s.Finish() {
			buf.Write(b)
		}
		got := buf.String()
		if clientProto == "chat_completions" && !strings.Contains(got, `"finish_reason":"stop"`) {
			t.Fatalf("chat stream pause_turn must map to stop:\n%s", got)
		}
		if clientProto == "responses" {
			var foundStatus bool
			for _, line := range strings.Split(got, "\n") {
				if !strings.HasPrefix(line, "data: ") {
					continue
				}
				var m map[string]any
				if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &m); err != nil {
					continue
				}
				if r, ok := m["response"].(map[string]any); ok {
					if r["status"] == "incomplete" {
						foundStatus = true
						if inc, ok := r["incomplete_details"].(map[string]any); ok && inc["reason"] == "max_output_tokens" {
							t.Fatalf("responses stream fabricated max_output_tokens:\n%s", got)
						}
					}
				}
			}
			if !foundStatus {
				t.Fatalf("responses stream missing status=incomplete:\n%s", got)
			}
		}
	}
}
