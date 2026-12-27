package gemini

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR93GeminiInboundSnakeCasePartKeys(t *testing.T) {
	// 官方 types.Content.model_dump() 的蛇形 part 键形态（data 按 base64 字符串）。
	body := []byte(`{
	  "model": "gemini-2.5-pro",
	  "contents": [
	    {"role":"user","parts":[
	      {"inline_data":{"mime_type":"image/png","data":"MTIz"}},
	      {"file_data":{"file_uri":"https://example.com/a.png","mime_type":"image/png"}}
	    ]},
	    {"role":"model","parts":[
	      {"function_call":{"name":"f","args":{"x":1}}},
	      {"text":"think","thought":true,"thought_signature":"c2ln"}
	    ]},
	    {"role":"user","parts":[
	      {"function_response":{"name":"f","response":{"output":"ok"}}}
	    ]}
	  ]
	}`)
	req, err := DecodeRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(req.Messages) != 3 {
		t.Fatalf("expected 3 messages, got %+v", req.Messages)
	}
	u0 := req.Messages[0].Content
	if len(u0) != 2 || u0[0].Type != ir.BlockImage || u0[0].Media.MediaType != "image/png" ||
		u0[1].Media == nil || u0[1].Media.URL != "https://example.com/a.png" {
		t.Fatalf("snake media part keys lost: %+v", u0)
	}
	m1 := req.Messages[1].Content
	if len(m1) != 2 || m1[0].Type != ir.BlockToolUse || m1[0].ToolUse == nil || m1[0].ToolUse.Name != "f" {
		t.Fatalf("function_call snake key lost: %+v", m1)
	}
	if m1[1].Type != ir.BlockThinking || m1[1].Thinking == nil ||
		m1[1].Thinking.Signature != "c2ln" {
		t.Fatalf("thought_signature snake key lost: %+v", m1[1])
	}
	u2 := req.Messages[2].Content
	if len(u2) != 1 || u2[0].Type != ir.BlockToolResult || u2[0].ToolResult == nil {
		t.Fatalf("function_response snake key lost: %+v", u2)
	}
}

func TestR93GeminiSnakePartKeysNeverBecomeOpaqueOrUnknown(t *testing.T) {
	// 单独 snake_case function_call part：绝不能被当成未建模内容变成 BlockOpaque。
	var wp wirePart
	if err := json.Unmarshal([]byte(`{"function_call":{"name":"ping","args":{}}}`), &wp); err != nil {
		t.Fatal(err)
	}
	if wp.FunctionCall == nil || wp.hasUnknownContent() || len(wp.raw) != 0 || len(wp.unknownKeys) != 0 {
		t.Fatalf("snake function_call misclassified as unknown: %+v", wp)
	}
}

func TestR93GeminiPartCamelCasePreferredOverSnake(t *testing.T) {
	var wp wirePart
	if err := json.Unmarshal([]byte(`{
	  "functionCall":{"name":"camel","args":{}},
	  "function_call":{"name":"snake","args":{}},
	  "thoughtSignature":"camel-sig",
	  "thought_signature":"snake-sig"
	}`), &wp); err != nil {
		t.Fatal(err)
	}
	if wp.FunctionCall == nil || wp.FunctionCall.Name != "camel" || wp.ThoughtSignature != "camel-sig" {
		t.Fatalf("camelCase part keys should win: %+v", wp)
	}
}
