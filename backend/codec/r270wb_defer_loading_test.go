package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r270wbEncodeAnthropic(t *testing.T, req *ir.Request) (map[string]any, []string) {
	t.Helper()
	r := req.Clone()
	r.Model = "claude-sonnet-4-5"
	oc, ok := codec.Outbound("anthropic")
	if !ok {
		t.Fatal("anthropic outbound not registered")
	}
	shapeNotes := codec.ShapeRequest(r, "anthropic", oc.Caps())
	body, err := oc.EncodeRequest(r)
	if err != nil {
		t.Fatalf("anthropic EncodeRequest: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	return doc, shapeNotes
}

func r270wbAnthropicTools(doc map[string]any) []map[string]any {
	raw := doc["tools"].([]any)
	out := make([]map[string]any, len(raw))
	for i, v := range raw {
		out[i] = v.(map[string]any)
	}
	return out
}

func TestR270WBResponsesDeferLoadingPreservedToAnthropic(t *testing.T) {
	body := []byte(`{
		"model": "gpt-5.4",
		"input": "weather in Paris?",
		"tools": [
			{"type":"function","name":"get_weather","description":"Look up weather",
			 "parameters":{"type":"object","properties":{"city":{"type":"string"}}},
			 "strict":true,"defer_loading":true},
			{"type":"function","name":"search_docs","description":"Search docs",
			 "parameters":{"type":"object","properties":{"q":{"type":"string"}}}}
		]
	}`)
	ic, ok := codec.Inbound("responses")
	if !ok {
		t.Fatal("responses inbound not registered")
	}
	req, err := ic.DecodeRequest(body)
	if err != nil {
		t.Fatalf("responses DecodeRequest: %v", err)
	}
	if len(req.Tools) != 2 {
		t.Fatalf("expected 2 tools, got %d", len(req.Tools))
	}
	if !req.Tools[0].DeferLoading {
		t.Fatalf("responses function tool defer_loading:true was lost on decode (IR DeferLoading=false)")
	}
	if req.Tools[1].DeferLoading {
		t.Fatalf("tool without defer_loading got DeferLoading=true")
	}

	adoc, anotes := r270wbEncodeAnthropic(t, req)
	ats := r270wbAnthropicTools(adoc)
	if ats[0]["defer_loading"] != true {
		t.Fatalf("anthropic tools[0] missing defer_loading:true: %#v", ats[0])
	}
	if _, has := ats[1]["defer_loading"]; has {
		t.Fatalf("anthropic tools[1] should omit defer_loading when false: %#v", ats[1])
	}
	if ats[0]["strict"] != true {
		t.Fatalf("anthropic tools[0] lost strict:true: %#v", ats[0])
	}
	if strings.Contains(strings.Join(anotes, "; "), "defer_loading") ||
		strings.Contains(strings.Join(codec.DescribeLossy(req, "anthropic", r270wbCaps(t, "anthropic")), "; "), "tool modifiers") {
		t.Fatalf("anthropic falsely reported defer_loading dropped: shape=%v lossy=%v", anotes, codec.DescribeLossy(req, "anthropic", r270wbCaps(t, "anthropic")))
	}

	// 非 Anthropic 家族如实报告 tool modifiers 丢失，出站体仍零泄漏 defer_loading。
	for _, target := range []string{"chat_completions", "responses", "gemini"} {
		oc, _ := codec.Outbound(target)
		lnotes := codec.DescribeLossy(req, target, oc.Caps())
		if !strings.Contains(strings.Join(lnotes, "; "), "dropped tool modifiers on 1 tool(s)") {
			t.Errorf("%s expected 'dropped tool modifiers on 1 tool(s)' note, got %v", target, lnotes)
		}
		r := req.Clone()
		r.Model = "gpt-4o"
		ob, err := oc.EncodeRequest(r)
		if err != nil {
			t.Fatalf("%s EncodeRequest: %v", target, err)
		}
		if strings.Contains(string(ob), "defer_loading") {
			t.Errorf("%s outbound wire leaked defer_loading: %s", target, ob)
		}
	}
}

func r270wbCaps(t *testing.T, name string) codec.Capabilities {
	t.Helper()
	oc, ok := codec.Outbound(name)
	if !ok {
		t.Fatalf("outbound %s missing", name)
	}
	return oc.Caps()
}

func TestR270WBToolsWithoutDeferLoadingPositive(t *testing.T) {
	body := []byte(`{
		"model": "gpt-5.4",
		"input": "hello",
		"tools": [
			{"type":"function","name":"get_weather","parameters":{"type":"object"},"strict":true},
			{"type":"function","name":"search_docs","parameters":{"type":"object"},"strict":false,"defer_loading":false}
		]
	}`)
	ic, _ := codec.Inbound("responses")
	req, err := ic.DecodeRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	if req.Tools[0].DeferLoading || req.Tools[1].DeferLoading {
		t.Fatalf("unexpected DeferLoading: %+v", req.Tools)
	}
	if req.Tools[0].Strict == nil || !*req.Tools[0].Strict ||
		req.Tools[1].Strict == nil || *req.Tools[1].Strict {
		t.Fatalf("strict flags not preserved: %+v", req.Tools)
	}
	adoc, _ := r270wbEncodeAnthropic(t, req)
	ats := r270wbAnthropicTools(adoc)
	if ats[0]["strict"] != true || ats[1]["strict"] != false {
		t.Fatalf("anthropic strict mismatch: %#v", ats)
	}
	if strings.Contains(r270wbJSONStr(t, adoc), "defer_loading") {
		t.Fatalf("anthropic body leaked defer_loading for false tools")
	}
	for _, target := range []string{"anthropic", "chat_completions", "responses", "gemini"} {
		notes := codec.DescribeLossy(req, target, r270wbCaps(t, target))
		if strings.Contains(strings.Join(notes, "; "), "tool modifiers") {
			t.Errorf("%s reported tool modifiers drop when none present: %v", target, notes)
		}
	}
}

func r270wbJSONStr(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
