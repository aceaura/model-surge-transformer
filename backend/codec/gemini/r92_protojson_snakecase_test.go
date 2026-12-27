package gemini

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR92GeminiInboundProtoJSONSnakeCaseAliases(t *testing.T) {
	body := []byte(`{
	  "model": "gemini-2.5-pro",
	  "system_instruction": {"parts":[{"text":"be precise"}]},
	  "contents": [{"role":"user","parts":[{"text":"hi"}]}],
	  "generation_config": {
	    "max_output_tokens": 2048,
	    "top_p": 0.8,
	    "top_k": 40,
	    "stop_sequences": ["END"],
	    "candidate_count": 2,
	    "presence_penalty": 0.1,
	    "frequency_penalty": 0.2,
	    "response_mime_type": "application/json",
	    "response_schema": {"type":"OBJECT","properties":{"ok":{"type":"BOOLEAN"}}},
	    "thinking_config": {"thinking_budget": 512, "include_thoughts": true}
	  },
	  "tools": [{"function_declarations":[
	    {"name":"lookup","parameters_json_schema":{"type":"object","properties":{"q":{"type":"string"}}}}
	  ]}],
	  "tool_config": {"function_calling_config":{"mode":"ANY","allowed_function_names":["lookup"]}},
	  "cached_content": "cachedContents/abc123"
	}`)
	req, err := DecodeRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	if req.MaxTokens != 2048 || req.TopP == nil || *req.TopP != 0.8 || req.TopK == nil || *req.TopK != 40 {
		t.Fatalf("generation_config numbers not decoded: %+v", req)
	}
	if len(req.StopSequences) != 1 || req.StopSequences[0] != "END" || req.Candidates == nil || *req.Candidates != 2 {
		t.Fatalf("stop_sequences/candidate_count not decoded: %+v", req)
	}
	if req.Thinking == nil || !req.Thinking.On() || req.Thinking.BudgetTokens != 512 {
		t.Fatalf("thinking_config snake alias not decoded: %+v", req.Thinking)
	}
	if req.ResponseFormat == nil || req.ResponseFormat.Kind != ir.ResponseFormatSchema {
		t.Fatalf("response_schema not decoded: %+v", req.ResponseFormat)
	}
	if len(req.Tools) != 1 || req.Tools[0].Name != "lookup" ||
		!strings.Contains(req.Tools[0].Schema, `"q":{"type":"string"}`) {
		t.Fatalf("function_declarations/parameters_json_schema not decoded: %+v", req.Tools)
	}
	if req.ToolChoice == nil || req.ToolChoice.Mode != ir.ToolChoiceTool || req.ToolChoice.Name != "lookup" {
		t.Fatalf("tool_config snake alias not decoded: %+v", req.ToolChoice)
	}
	foundSys := false
	for _, b := range req.System {
		if b.Text == "be precise" {
			foundSys = true
		}
	}
	if !foundSys {
		t.Fatalf("system_instruction not decoded into req.System: %+v", req.System)
	}
	foundCacheNote := false
	for _, n := range req.DecodeNotes {
		if strings.Contains(n, "cachedContents/abc123") {
			foundCacheNote = true
		}
		if strings.Contains(n, "function_declarations") {
			t.Errorf("function_declarations wrongly reported as skipped native tool: %s", n)
		}
	}
	if !foundCacheNote {
		t.Errorf("cached_content drop note missing: %v", req.DecodeNotes)
	}
}

func TestR92GeminiProtoJSONCamelCasePreferred(t *testing.T) {
	req, err := DecodeRequest([]byte(`{
	  "systemInstruction": {"parts":[{"text":"camel sys"}]},
	  "system_instruction": {"parts":[{"text":"snake sys"}]},
	  "contents": [{"role":"user","parts":[{"text":"hi"}]}],
	  "generationConfig": {"maxOutputTokens": 100},
	  "generation_config": {"maxOutputTokens": 999, "max_output_tokens": 888}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if req.MaxTokens != 100 {
		t.Fatalf("generationConfig camelCase should win, got %d", req.MaxTokens)
	}
	for _, b := range req.System {
		if b.Text == "snake sys" {
			t.Fatalf("systemInstruction camelCase should win: %+v", req.System)
		}
	}
}

func TestR92GeminiInboundTopKAcceptsFloatFromOfficialSDK(t *testing.T) {
	// 官方 google-genai Python SDK 真实线上发 "topK":40.0（top_k 注解为 float）。
	req, err := DecodeRequest([]byte(`{
	  "contents":[{"role":"user","parts":[{"text":"hi"}]}],
	  "generationConfig":{"topK":40.0}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if req.TopK == nil || *req.TopK != 40 {
		t.Fatalf("topK 40.0 not decoded: %+v", req.TopK)
	}

	// snake_case 浮点同样兼容
	req2, err := DecodeRequest([]byte(`{
	  "contents":[{"role":"user","parts":[{"text":"hi"}]}],
	  "generation_config":{"top_k":25.0}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if req2.TopK == nil || *req2.TopK != 25 {
		t.Fatalf("top_k 25.0 not decoded: %+v", req2.TopK)
	}
}

func TestR92OutboundGenerateCfgAndDeclStillCamelCase(t *testing.T) {
	mt := 1024
	cfg := wireGenerateCfg{MaxOutputTokens: &mt, ResponseMimeType: "application/json"}
	b, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(b, []byte(`"maxOutputTokens":1024`)) || bytes.Contains(b, []byte("max_output_tokens")) {
		t.Fatalf("wireGenerateCfg outbound keys polluted: %s", b)
	}
	d, err := json.Marshal(wireFunctionDecl{Name: "f", ParametersJSONSchema: json.RawMessage(`{"type":"object"}`)})
	if err != nil || !bytes.Contains(d, []byte(`"parametersJsonSchema"`)) || bytes.Contains(d, []byte("parameters_json_schema")) {
		t.Fatalf("wireFunctionDecl outbound keys polluted: %s err=%v", d, err)
	}
}
