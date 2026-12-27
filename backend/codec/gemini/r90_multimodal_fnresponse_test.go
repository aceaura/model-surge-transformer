package gemini

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR90GeminiInboundMultimodalFunctionResponseParts(t *testing.T) {
	body := []byte(`{
	  "model": "gemini-3-pro",
	  "contents": [
	    {"role":"user","parts":[{"text":"take screenshot"}]},
	    {"role":"model","parts":[{"functionCall":{"name":"screenshot","args":{}}}]},
	    {"role":"user","parts":[{"functionResponse":{
	      "name":"screenshot",
	      "response":{"output":"captured screen"},
	      "parts":[
	        {"inlineData":{"mimeType":"image/png","data":"iVBORw0KGgo=","displayName":"shot.png"}},
	        {"fileData":{"mimeType":"application/pdf","fileUri":"https://example.com/report.pdf","displayName":"report.pdf"}}
	      ]
	    }}]}
	  ]
	}`)
	req, err := DecodeRequest(body)
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	if len(req.Messages) != 3 {
		t.Fatalf("expected 3 messages, got %d", len(req.Messages))
	}
	last := req.Messages[2]
	if last.Role != ir.RoleUser || len(last.Content) != 1 {
		t.Fatalf("expected one tool_result block in user message, got %+v", last.Content)
	}
	tr := last.Content[0].ToolResult
	if tr == nil || tr.IsError {
		t.Fatalf("unexpected tool result: %+v", tr)
	}
	if len(tr.Content) != 3 {
		t.Fatalf("expected text + 2 media blocks, got %+v", tr.Content)
	}
	if tr.Content[0].Type != ir.BlockText || tr.Content[0].Text != "captured screen" {
		t.Errorf("text block mismatch: %+v", tr.Content[0])
	}
	if tr.Content[1].Type != ir.BlockImage || tr.Content[1].Media == nil ||
		tr.Content[1].Media.Data != "iVBORw0KGgo=" || tr.Content[1].Media.Name != "shot.png" {
		t.Errorf("inline image block mismatch: %+v", tr.Content[1])
	}
	if tr.Content[2].Type != ir.BlockDocument || tr.Content[2].Media == nil ||
		tr.Content[2].Media.URL != "https://example.com/report.pdf" {
		t.Errorf("file pdf block mismatch: %+v", tr.Content[2])
	}
}

func TestR90GeminiInboundMultimodalFunctionResponseReachesAnthropicToolResult(t *testing.T) {
	body := []byte(`{
	  "model": "m",
	  "contents": [
	    {"role":"model","parts":[{"functionCall":{"id":"call-1","name":"look","args":{}}}]},
	    {"role":"user","parts":[{"functionResponse":{
	      "id":"call-1","name":"look",
	      "response":{"output":""},
	      "parts":[{"inlineData":{"mimeType":"image/jpeg","data":"L9j/"}}]
	    }}]}
	  ]
	}`)
	req, err := DecodeRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	ir.Sanitize(req)
	req.Model = "claude-sonnet-4-6"

	anth, ok := codec.Outbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("no anthropic outbound")
	}
	enc, err := anth.EncodeRequest(req)
	if err != nil {
		t.Fatalf("anthropic encode: %v", err)
	}
	if !bytes.Contains(enc, []byte(`"type":"tool_result"`)) || !bytes.Contains(enc, []byte(`"type":"image"`)) {
		t.Fatalf("expected image inside anthropic tool_result content, got %s", enc)
	}

	// 无正文本有多媒体时不塞空 text 块进 ToolResult.Content。
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.Type == ir.BlockToolResult && b.ToolResult != nil {
				for _, sub := range b.ToolResult.Content {
					if sub.Type == ir.BlockText && sub.Text == "" {
						t.Errorf("unexpected empty text block in tool result: %+v", b.ToolResult.Content)
					}
				}
			}
		}
	}
}

func TestR90GeminiInboundFunctionResponsePartsSnakeCaseOfficialSDK(t *testing.T) {
	// 官方 google-genai Python SDK 实际在线路上发出的嵌套命名（真实抓包形态）。
	body := []byte(`{
	  "model": "gemini-3-pro",
	  "contents": [{"role":"user","parts":[{"functionResponse":{
	    "name":"capture_screen",
	    "response":{"output":"ok"},
	    "parts":[
	      {"inline_data":{"mime_type":"image/png","data":"iVBORw0KGgo=","display_name":"shot.png"}},
	      {"file_data":{"file_uri":"https://example.com/r.pdf","mime_type":"application/pdf"}}
	    ]
	  }}]}]
	}`)
	req, err := DecodeRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	tr := req.Messages[0].Content[0].ToolResult
	if len(tr.Content) != 3 {
		t.Fatalf("snake_case media parts lost: %+v", tr.Content)
	}
	if tr.Content[1].Type != ir.BlockImage || tr.Content[1].Media.MediaType != "image/png" ||
		tr.Content[1].Media.Data != "iVBORw0KGgo=" || tr.Content[1].Media.Name != "shot.png" {
		t.Errorf("snake_case inline_data wrong: %+v", tr.Content[1])
	}
	if tr.Content[2].Type != ir.BlockDocument || tr.Content[2].Media.URL != "https://example.com/r.pdf" ||
		tr.Content[2].Media.MediaType != "application/pdf" {
		t.Errorf("snake_case file_data wrong: %+v", tr.Content[2])
	}
}

func TestR90GeminiPlainFunctionResponseUnchangedAndOutboundOmitsParts(t *testing.T) {
	req, err := DecodeRequest([]byte(`{
	  "contents": [
	    {"role":"model","parts":[{"functionCall":{"name":"f","args":{}}}]},
	    {"role":"user","parts":[{"functionResponse":{"name":"f","response":{"output":"ok"}}}]}
	  ]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	tr := req.Messages[1].Content[0].ToolResult
	if len(tr.Content) != 1 || tr.Content[0].Text != "ok" {
		t.Fatalf("plain functionResponse changed: %+v", tr.Content)
	}

	// 出站编码器不带 Parts：确认 marshal wireFunctionResp 不产生 parts 键。
	raw, err := json.Marshal(wireFunctionResp{Name: "f", Response: json.RawMessage(`{"output":"ok"}`)})
	if err != nil || bytes.Contains(raw, []byte("parts")) {
		t.Fatalf("outbound wireFunctionResp leaked parts key: %s err=%v", raw, err)
	}
}
