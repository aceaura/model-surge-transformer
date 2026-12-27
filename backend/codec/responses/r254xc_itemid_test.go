package responses_test

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
)

type r254xcOutItem struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	Content   []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

func r254xcRoundtrip(t *testing.T, body []byte) []r254xcOutItem {
	t.Helper()
	oc, _ := codec.Outbound("responses")
	ic, _ := codec.Inbound("responses")
	resp, err := oc.DecodeResponse(body)
	if err != nil {
		t.Fatalf("DecodeResponse: %v", err)
	}
	out, err := ic.EncodeResponse(resp)
	if err != nil {
		t.Fatalf("EncodeResponse: %v", err)
	}
	var wire struct {
		Output []r254xcOutItem `json:"output"`
	}
	if err := json.Unmarshal(out, &wire); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return wire.Output
}

func TestR254XCNonStreamResponseMessageItemIDPreserved(t *testing.T) {
	body := []byte(`{"id":"resp_msg_ids","object":"response","created_at":1700000000,"status":"completed","model":"gpt-5.1",` +
		`"output":[{"type":"message","id":"msg_0a1b2c3d","role":"assistant","status":"completed",` +
		`"content":[{"type":"output_text","text":"part one","annotations":[]}]},` +
		`{"type":"message","id":"msg_9z8y7x6w","role":"assistant","status":"completed",` +
		`"content":[{"type":"output_text","text":"part two","annotations":[]}]}],` +
		`"usage":{"input_tokens":10,"output_tokens":6,"total_tokens":16}}`)
	items := r254xcRoundtrip(t, body)
	if len(items) != 2 {
		t.Fatalf("want 2 output message items, got %d: %+v", len(items), items)
	}
	if items[0].Type != "message" || items[0].ID != "msg_0a1b2c3d" ||
		len(items[0].Content) != 1 || items[0].Content[0].Text != "part one" {
		t.Fatalf("first message item mismatch: %+v", items[0])
	}
	if items[1].Type != "message" || items[1].ID != "msg_9z8y7x6w" ||
		len(items[1].Content) != 1 || items[1].Content[0].Text != "part two" {
		t.Fatalf("second message item mismatch: %+v", items[1])
	}
}

func TestR254XCPositiveSingleMessageAndToolItemRoundTrip(t *testing.T) {
	body := []byte(`{"id":"resp_ctrl1","object":"response","created_at":1700000000,"status":"completed","model":"gpt-5.1",` +
		`"output":[{"type":"message","id":"msg_single99","role":"assistant","status":"completed",` +
		`"content":[{"type":"output_text","text":"checking weather","annotations":[]}]},` +
		`{"type":"function_call","id":"fc_item01","call_id":"callWx9kLm2pQ7","name":"get_weather",` +
		`"arguments":"{\"city\":\"Paris\"}","status":"completed"}],` +
		`"usage":{"input_tokens":10,"output_tokens":6,"total_tokens":16}}`)
	items := r254xcRoundtrip(t, body)
	if len(items) != 2 || items[0].Type != "message" || items[1].Type != "function_call" {
		t.Fatalf("unexpected output item count/types: %+v", items)
	}
	if len(items[0].Content) != 1 || items[0].Content[0].Text != "checking weather" {
		t.Fatalf("message content changed: %+v", items[0].Content)
	}
	if items[1].CallID != "callWx9kLm2pQ7" || items[1].Name != "get_weather" || items[1].Arguments != `{"city":"Paris"}` {
		t.Fatalf("function_call item changed: %+v", items[1])
	}
}
