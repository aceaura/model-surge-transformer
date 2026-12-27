package gemini

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func decodeRespParts(t *testing.T, parts string) *ir.Response {
	t.Helper()
	body := `{"candidates":[{"content":{"role":"model","parts":` + parts + `},"finishReason":"STOP"}]}`
	r, err := (outboundCodec{}).DecodeResponse([]byte(body))
	if err != nil {
		t.Fatalf("DecodeResponse: %v", err)
	}
	return r
}

func TestTextPartThoughtSignatureRoundTripNonStream(t *testing.T) {
	r := decodeRespParts(t, `[
		{"thought":true,"text":"reason","thoughtSignature":"s1"},
		{"text":"answer","thoughtSignature":"s2"}
	]`)
	if len(r.Content) != 3 {
		t.Fatalf("expected 3 blocks, got %+v", r.Content)
	}
	if r.Content[0].Thinking == nil || r.Content[0].Thinking.Signature != "s1" ||
		r.Content[1].Text != "answer" ||
		r.Content[2].Thinking == nil || r.Content[2].Thinking.Text != "" || r.Content[2].Thinking.Signature != "s2" {
		t.Fatalf("unexpected block layout: %+v", r.Content)
	}

	// Gemini 出站请求编码：仅签名块并回紧邻文本 part 自身，逐形还原。
	reqBody, err := EncodeRequest(&ir.Request{Model: "m", Messages: []ir.Message{{
		Role: ir.RoleAssistant, Content: r.Content,
	}}})
	if err != nil {
		t.Fatalf("EncodeRequest: %v", err)
	}
	if !strings.Contains(string(reqBody), `{"text":"answer","thoughtSignature":"s2"}`) {
		t.Fatalf("signature not merged back onto text part: %s", reqBody)
	}
	var w wireRequest
	if err := json.Unmarshal(reqBody, &w); err != nil {
		t.Fatal(err)
	}
	if len(w.Contents) != 1 || len(w.Contents[0].Parts) != 2 {
		t.Fatalf("expected 2 parts, got %s", reqBody)
	}

	// 入站响应编码同样并回文本 part。
	inBody, err := (inboundCodec{}).EncodeResponse(r)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(inBody), `"thoughtSignature":"s2"`) ||
		!strings.Contains(string(inBody), `"text":"answer","thoughtSignature":"s2"`) {
		t.Fatalf("inbound EncodeResponse must merge text part signature: %s", inBody)
	}
}

func TestTextPartThoughtSignatureCrossFamilyNotForged(t *testing.T) {
	// 异族签名不得被当作 gemini 签名写进文本 part，也不得残留空 thought part。
	reqBody, err := EncodeRequest(&ir.Request{Model: "m", Messages: []ir.Message{{
		Role: ir.RoleAssistant,
		Content: []ir.Block{
			{Type: ir.BlockText, Text: "answer"},
			{Type: ir.BlockThinking, Thinking: &ir.Thinking{Signature: "gAAAA-foreign", SignatureFrom: "responses"}},
		},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(reqBody), "thoughtSignature") || strings.Contains(string(reqBody), `"thought":true`) {
		t.Fatalf("foreign signature leaked into gemini request: %s", reqBody)
	}
}

func TestStreamTextPartSignatureSurvivesDuplicateTextAndStandalone(t *testing.T) {
	dec := (outboundCodec{}).NewStreamDecoder()
	frames := []string{
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"Hello","thoughtSignature":"sig-a"}]}}]}`,
		// 累计式重发相同文本、只新带签名：classifyText !ok 也不能吞掉签名。
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"Hello","thoughtSignature":"sig-b"}]}}]}`,
		// 无 text 的独立签名 part。
		`{"candidates":[{"content":{"role":"model","parts":[{"thoughtSignature":"sig-c"}]},"finishReason":"STOP"}]}`,
	}
	var agg ir.Aggregator
	for _, f := range frames {
		evs, err := dec.Feed("", f)
		if err != nil {
			t.Fatalf("Feed: %v", err)
		}
		for _, ev := range evs {
			agg.Add(ev)
		}
	}
	for _, ev := range dec.Finish() {
		agg.Add(ev)
	}
	r := agg.Response()
	var sigs []string
	texts := ""
	for _, b := range r.Content {
		if b.Thinking != nil && b.Thinking.Signature != "" {
			sigs = append(sigs, b.Thinking.Signature)
		}
		if b.Type == ir.BlockText {
			texts += b.Text
		}
	}
	if strings.Join(sigs, ",") != "sig-a,sig-b,sig-c" {
		t.Fatalf("signatures = %v, content = %+v", sigs, r.Content)
	}
	if texts != "Hello" {
		t.Fatalf("text = %q, want Hello", texts)
	}
}

func TestInboundDecodeRequestTextPartThoughtSignature(t *testing.T) {
	req, err := DecodeRequest([]byte(`{
		"model":"m",
		"contents":[{"role":"model","parts":[
			{"text":"hi there","thoughtSignature":"txt-sig"},
			{"thoughtSignature":"solo-sig"}
		]}]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	out, err := EncodeRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	var w wireRequest
	if err := json.Unmarshal(out, &w); err != nil {
		t.Fatal(err)
	}
	if len(w.Contents) != 1 || len(w.Contents[0].Parts) != 2 ||
		w.Contents[0].Parts[0].ThoughtSignature != "txt-sig" ||
		w.Contents[0].Parts[1].ThoughtSignature != "solo-sig" {
		t.Fatalf("inbound roundtrip lost text signatures: %s", out)
	}
	// 非流式与流式解码器事件一致性冒烟：流式 SSE 也能被入站编码器消费。
}
