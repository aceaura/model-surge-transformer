package codec_test

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
)

func r290tcResponsesBody(created, completed string) string {
	return `{"id":"resp_R290TC1","object":"response","created_at":` + created + `,"completed_at":` + completed + `,` +
		`"model":"gpt-5","status":"completed","parallel_tool_calls":true,"tool_choice":"auto","tools":[],` +
		`"output":[{"type":"message","id":"msg_R290TC1","role":"assistant","status":"completed",` +
		`"content":[{"type":"output_text","text":"Hello R290C","annotations":[]} ]},` +
		`{"type":"function_call","id":"fc_R290TC1","call_id":"callWx9kLm2pQ7","name":"get_weather","arguments":"{\"city\":\"SF\"}","status":"completed"}],` +
		`"usage":{"input_tokens":12,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0},"output_tokens":7,"output_tokens_details":{"reasoning_tokens":0},"total_tokens":19}}`
}

func TestR290TCResponsesDecodeAcceptsSDKFloatCreatedAt(t *testing.T) {
	oc, ok := codec.Outbound("responses")
	if !ok {
		t.Fatal("responses outbound missing")
	}
	resp, err := oc.DecodeResponse([]byte(r290tcResponsesBody("1700000000.0", "1700000001.0")))
	if err != nil {
		t.Fatalf("DecodeResponse rejected official-SDK float timestamps: %v", err)
	}
	if resp.Created != 1700000000 || resp.CompletedAt != 1700000001 {
		t.Fatalf("timestamps = (%d, %d), want (1700000000, 1700000001)", resp.Created, resp.CompletedAt)
	}
	if len(resp.Content) != 2 || resp.Content[0].Text != "Hello R290C" ||
		resp.Content[1].ToolUse == nil || resp.Content[1].ToolUse.ID != "callWx9kLm2pQ7" {
		t.Fatalf("decoded content mismatch: %+v", resp.Content)
	}
}

func TestR290TCResponsesFloatTimestampRoundtripWire(t *testing.T) {
	oc, _ := codec.Outbound("responses")
	resp, notes, err := oc.(codec.LossyResponseDecoder).DecodeResponseLossy([]byte(r290tcResponsesBody("1700000000.0", "1700000001.0")))
	if err != nil {
		t.Fatalf("DecodeResponseLossy rejected float timestamps: %v (notes=%v)", err, notes)
	}
	ic, ok := codec.Inbound("responses")
	if !ok {
		t.Fatal("responses inbound missing")
	}
	raw, err := ic.EncodeResponse(resp)
	if err != nil {
		t.Fatalf("EncodeResponse: %v", err)
	}
	var wire struct {
		CreatedAt   json.Number `json:"created_at"`
		CompletedAt json.Number `json:"completed_at"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("decode re-encoded wire: %v", err)
	}
	if wire.CreatedAt.String() != "1700000000" || wire.CompletedAt.String() != "1700000001" {
		t.Fatalf("re-encoded timestamps = %s/%s, want integer seconds", wire.CreatedAt, wire.CompletedAt)
	}
}

func TestR290TCPositiveResponsesIntegerTimestamps(t *testing.T) {
	oc, _ := codec.Outbound("responses")
	resp, err := oc.DecodeResponse([]byte(r290tcResponsesBody("1700000000", "1700000001")))
	if err != nil {
		t.Fatalf("integer timestamps must decode: %v", err)
	}
	if resp.Created != 1700000000 || resp.CompletedAt != 1700000001 {
		t.Fatalf("timestamps = (%d, %d)", resp.Created, resp.CompletedAt)
	}
}

func TestR290TCPositiveNonNumericCreatedAtStillRejected(t *testing.T) {
	oc, _ := codec.Outbound("responses")
	_, err := oc.DecodeResponse([]byte(r290tcResponsesBody(`"not-a-number"`, `null`)))
	if err == nil {
		t.Fatal("expected non-numeric created_at to still fail decoding")
	}
}
