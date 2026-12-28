package codec_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
)

func r270wcAnthropicEncode(t *testing.T, srcProto, body string) (map[string]any, []string, []byte) {
	t.Helper()
	ic, ok := codec.Inbound(srcProto)
	if !ok {
		t.Fatalf("inbound %s missing", srcProto)
	}
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("%s DecodeRequest: %v", srcProto, err)
	}
	req.Model = "claude-sonnet-4-5"
	oc, _ := codec.Outbound("anthropic")
	notes := codec.ShapeRequest(req, "anthropic", oc.Caps())
	raw, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("anthropic EncodeRequest: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return doc, notes, raw
}

func r270wcStrings(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, len(arr))
	for i, x := range arr {
		out[i], _ = x.(string)
	}
	return out
}

func TestR270WCAnthropicBlankStopSequencesDroppedWithNote(t *testing.T) {
	// 子用例 1：Chat stop 标量纯空白（" "）映射到 Anthropic 必须剔除并记注记。
	doc, notes, raw := r270wcAnthropicEncode(t, "chat_completions",
		`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}],"stop":" "}`)
	if _, ok := doc["stop_sequences"]; ok {
		t.Fatalf("blank scalar Chat stop became Anthropic stop_sequences: %s", raw)
	}
	if !strings.Contains(strings.Join(notes, "; "), "dropped stop_sequences") {
		t.Errorf("expected dropped stop_sequences note, got %v", notes)
	}

	// 子用例 2：混合数组只剔除纯空白项，保留含非空白字符的原串（含首尾空格）。
	doc2, notes2, raw2 := r270wcAnthropicEncode(t, "anthropic",
		`{"model":"claude-sonnet-4-5","max_tokens":64,"messages":[{"role":"user","content":"hi"}],"stop_sequences":["", " ", "\t", "END", " <done> ", "\n\n"]}`)
	got2 := r270wcStrings(doc2["stop_sequences"])
	if !reflect.DeepEqual(got2, []string{"END", " <done> ", "\n\n"}) {
		t.Fatalf("mixed stop_sequences mismatch: got %#v raw=%s", got2, raw2)
	}
	if !strings.Contains(strings.Join(notes2, "; "), "dropped stop_sequences") {
		t.Errorf("expected dropped stop_sequences note on partial removal, got %v", notes2)
	}

	// 子用例 3：Chat stop 数组全为空白时省略整个 stop_sequences 键。
	doc3, notes3, raw3 := r270wcAnthropicEncode(t, "chat_completions",
		`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}],"stop":["", " \t "]}`)
	if _, ok := doc3["stop_sequences"]; ok {
		t.Fatalf("all-blank stop array still emitted stop_sequences: %s", raw3)
	}
	if !strings.Contains(strings.Join(notes3, "; "), "dropped stop_sequences") {
		t.Errorf("expected dropped stop_sequences note for all-blank array, got %v", notes3)
	}
}

func TestR270WCExplicitZeroSamplingAndStopPositive(t *testing.T) {
	doc, notes, _ := r270wcAnthropicEncode(t, "chat_completions",
		`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}],"temperature":0,"top_p":0,"stop":["END","DONE"]}`)
	if v, ok := doc["temperature"]; !ok || v != float64(0) {
		t.Fatalf("explicit temperature:0 lost: %#v", doc["temperature"])
	}
	if v, ok := doc["top_p"]; !ok || v != float64(0) {
		t.Fatalf("explicit top_p:0 lost: %#v", doc["top_p"])
	}
	if !reflect.DeepEqual(r270wcStrings(doc["stop_sequences"]), []string{"END", "DONE"}) {
		t.Fatalf("non-blank stop sequences altered: %#v", doc["stop_sequences"])
	}
	if strings.Contains(strings.Join(notes, "; "), "dropped stop_sequences") {
		t.Fatalf("non-blank stop sequences falsely reported as dropped: %v", notes)
	}

	// Chat 标量空串 stop 在入站已按未设置处理：不得误报 blank stop 丢失。
	docEmpty, notesEmpty, _ := r270wcAnthropicEncode(t, "chat_completions",
		`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}],"stop":""}`)
	if _, ok := docEmpty["stop_sequences"]; ok {
		t.Fatalf("empty scalar stop produced stop_sequences")
	}
	if strings.Contains(strings.Join(notesEmpty, "; "), "dropped stop_sequences") {
		t.Fatalf("empty scalar stop falsely reported dropped stop_sequences: %v", notesEmpty)
	}

	// Gemini 显式零采样与正常 stopSequences 保真。
	docG, notesG, _ := r270wcAnthropicEncode(t, "gemini",
		`{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"temperature":0,"topP":0,"topK":0,"stopSequences":["<eos>"]}}`)
	if docG["temperature"] != float64(0) || docG["top_p"] != float64(0) || docG["top_k"] != float64(0) {
		t.Fatalf("Gemini explicit zero sampling lost: %v", docG)
	}
	if !reflect.DeepEqual(r270wcStrings(docG["stop_sequences"]), []string{"<eos>"}) {
		t.Fatalf("Gemini stopSequences altered: %#v", docG["stop_sequences"])
	}
	if strings.Contains(strings.Join(notesG, "; "), "dropped stop_sequences") {
		t.Fatalf("Gemini non-blank stopSequences falsely reported dropped: %v", notesG)
	}
}
