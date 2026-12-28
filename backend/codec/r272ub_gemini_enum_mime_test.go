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

func r272ubDecodeGeminiReq(t *testing.T, body string) ([]byte, map[string]any) {
	t.Helper()
	ic, _ := codec.Inbound("gemini")
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("gemini DecodeRequest: %v", err)
	}
	req.Model = "gemini-2.5-flash"
	oc, _ := codec.Outbound("gemini")
	out, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("gemini EncodeRequest: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("unmarshal re-encoded request: %v", err)
	}
	return out, m
}

func r272ubGenerationConfig(t *testing.T, m map[string]any) map[string]any {
	t.Helper()
	gc, ok := m["generationConfig"].(map[string]any)
	if !ok {
		t.Fatalf("missing generationConfig in %v", m)
	}
	return gc
}

func TestR272UBGeminiEnumMimeTypeRoundtrip(t *testing.T) {
	in := `{"contents":[{"role":"user","parts":[{"text":"Classify sentiment: great battery life"}]}],"generationConfig":{"responseMimeType":"text/x.enum","responseSchema":{"type":"STRING","enum":["POSITIVE","NEGATIVE","NEUTRAL"]}}}`
	_, m := r272ubDecodeGeminiReq(t, in)
	gc := r272ubGenerationConfig(t, m)
	if gc["responseMimeType"] != "text/x.enum" {
		t.Fatalf("responseMimeType rewritten: got %v want text/x.enum (generationConfig=%v)", gc["responseMimeType"], gc)
	}
	rs, ok := gc["responseSchema"].(map[string]any)
	if !ok {
		t.Fatalf("missing responseSchema: %v", gc)
	}
	if rs["type"] != "STRING" {
		t.Fatalf("enum schema type lost: %v", rs)
	}
	en, ok := rs["enum"].([]any)
	if !ok || len(en) != 3 || en[0] != "POSITIVE" {
		t.Fatalf("enum values lost: %v", rs["enum"])
	}
}

func TestR272UBGeminiEnumMimeTypeCloneAndRequestRoundtrip(t *testing.T) {
	ic, _ := codec.Inbound("gemini")
	in := `{"contents":[{"role":"user","parts":[{"text":"Pick category"}]}],"generationConfig":{"responseMimeType":"text/x.enum","responseSchema":{"enum":["A","B"],"type":"STRING"}}}`
	req, err := ic.DecodeRequest([]byte(in))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	req.Model = "gemini-2.5-flash"
	cl := req.Clone()
	oc, _ := codec.Outbound("gemini")
	out, err := oc.EncodeRequest(cl)
	if err != nil {
		t.Fatalf("encode cloned: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if gc := r272ubGenerationConfig(t, m); gc["responseMimeType"] != "text/x.enum" {
		t.Fatalf("cloned request lost text/x.enum mime: %v", gc)
	}
}

func TestR272UBGeminiJSONMimeTypeControls(t *testing.T) {
	// 对照 1：普通 application/json 往返仍保持 application/json。
	_, m := r272ubDecodeGeminiReq(t, `{"contents":[{"role":"user","parts":[{"text":"JSON please"}]}],"generationConfig":{"responseMimeType":"application/json"}}`)
	if gc := r272ubGenerationConfig(t, m); gc["responseMimeType"] != "application/json" {
		t.Fatalf("application/json mime changed: %v", gc["responseMimeType"])
	}

	// 对照 2：跨族 OpenAI json_schema -> Gemini 仍编码 application/json。
	cic, _ := codec.Inbound("chat_completions")
	creq, err := cic.DecodeRequest([]byte(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}],"response_format":{"type":"json_schema","json_schema":{"name":"Sentiment","schema":{"type":"object","properties":{"label":{"type":"string"}}}}}}`))
	if err != nil {
		t.Fatalf("chat request decode: %v", err)
	}
	creq.Model = "gemini-2.5-flash"
	goc, _ := codec.Outbound("gemini")
	out, err := goc.EncodeRequest(creq)
	if err != nil {
		t.Fatalf("gemini encode from chat: %v", err)
	}
	var cm map[string]any
	if err := json.Unmarshal(out, &cm); err != nil {
		t.Fatalf("unmarshal chat->gemini: %v", err)
	}
	if gc := r272ubGenerationConfig(t, cm); gc["responseMimeType"] != "application/json" {
		t.Fatalf("cross-family chat schema leaked mime: %v", gc["responseMimeType"])
	}
}
