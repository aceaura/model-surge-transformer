// Placement: backend/codec/r326pb_blank_stop_quota_test.go
// Package: codec_test (external test package; cross-family inbound/outbound via codec registry).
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

// r326pbEncode 把 srcProto 入站请求体整形并编码到 outProto，返回出站 JSON 文档与注记。
func r326pbEncode(t *testing.T, srcProto, body, outProto string) (map[string]any, []string) {
	t.Helper()
	ic, ok := codec.Inbound(srcProto)
	if !ok {
		t.Fatalf("inbound %s missing", srcProto)
	}
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("%s DecodeRequest: %v", srcProto, err)
	}
	oc, ok := codec.Outbound(outProto)
	if !ok {
		t.Fatalf("outbound %s missing", outProto)
	}
	notes := codec.ShapeRequest(req, outProto, oc.Caps())
	raw, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("%s EncodeRequest: %v", outProto, err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return doc, notes
}

func r326pbStrings(v any) []string {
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

// r326pbStopOf 取出出站文档里的停止序列数组（chat=stop，gemini=generationConfig.stopSequences，
// anthropic=stop_sequences）。
func r326pbStopOf(doc map[string]any) []string {
	if v, ok := doc["stop"]; ok {
		return r326pbStrings(v)
	}
	if v, ok := doc["stop_sequences"]; ok {
		return r326pbStrings(v)
	}
	if cfg, ok := doc["generationConfig"].(map[string]any); ok {
		return r326pbStrings(cfg["stopSequences"])
	}
	return nil
}

// TestR326PBBlankStopDoesNotConsumeChatQuota：Chat 目标上限 4 条。客户端（anthropic 入站）
// 给了 1 条纯空白 + 4 条有效停止序列。空白项不承载任何停止边界，必须先剔除再套数量上限，
// 否则空白挤占配额、把客户端真正关心的第 4 条有效序列 "D" 静默截掉。
func TestR326PBBlankStopDoesNotConsumeChatQuota(t *testing.T) {
	doc, notes := r326pbEncode(t, "anthropic",
		`{"model":"claude-sonnet-4-5","max_tokens":64,"messages":[{"role":"user","content":"hi"}],"stop_sequences":[" ","A","B","C","D"]}`,
		"chat_completions")
	got := r326pbStopOf(doc)
	if !reflect.DeepEqual(got, []string{"A", "B", "C", "D"}) {
		t.Fatalf("空白项挤占配额导致有效序列被截：got %#v，想要 [A B C D]（notes=%v）", got, notes)
	}
}

// TestR326PBBlankStopDoesNotConsumeGeminiQuota：Gemini 目标上限 5 条。1 条空白 + 5 条有效，
// 必须先剔空白再截断，保住全部 5 条有效序列。
func TestR326PBBlankStopDoesNotConsumeGeminiQuota(t *testing.T) {
	doc, notes := r326pbEncode(t, "anthropic",
		`{"model":"claude-sonnet-4-5","max_tokens":64,"messages":[{"role":"user","content":"hi"}],"stop_sequences":["\t","A","B","C","D","E"]}`,
		"gemini")
	got := r326pbStopOf(doc)
	if !reflect.DeepEqual(got, []string{"A", "B", "C", "D", "E"}) {
		t.Fatalf("空白项挤占 Gemini 配额：got %#v，想要 [A B C D E]（notes=%v）", got, notes)
	}
}

// TestR326PBBlankStopRemovedOnChatTarget：即使未超配额，纯空白停止序列也不应原样发往
// Chat 上游（空串/纯空格在上游被判参数不合法或无意义），剔除并留痕。
func TestR326PBBlankStopRemovedOnChatTarget(t *testing.T) {
	doc, notes := r326pbEncode(t, "anthropic",
		`{"model":"claude-sonnet-4-5","max_tokens":64,"messages":[{"role":"user","content":"hi"}],"stop_sequences":["","END"]}`,
		"chat_completions")
	got := r326pbStopOf(doc)
	if !reflect.DeepEqual(got, []string{"END"}) {
		t.Fatalf("空白停止序列未剔除：got %#v，想要 [END]", got)
	}
	if !strings.Contains(strings.Join(notes, "; "), "dropped stop_sequences") {
		t.Errorf("剔除空白停止序列应留痕，notes=%v", notes)
	}
}

// TestR326PBControlNonBlankTruncationStillWorks 是对照组：非空白序列超上限仍按上限截断
// 并留痕（修复前后都 PASS），证明修复没有破坏既有截断语义。
func TestR326PBControlNonBlankTruncationStillWorks(t *testing.T) {
	doc, notes := r326pbEncode(t, "anthropic",
		`{"model":"claude-sonnet-4-5","max_tokens":64,"messages":[{"role":"user","content":"hi"}],"stop_sequences":["A","B","C","D","E","F"]}`,
		"chat_completions")
	got := r326pbStopOf(doc)
	if !reflect.DeepEqual(got, []string{"A", "B", "C", "D"}) {
		t.Fatalf("非空白超上限应截到 4 条：got %#v", got)
	}
	if !strings.Contains(strings.Join(notes, "; "), "stop_sequences") {
		t.Errorf("截断应留痕，notes=%v", notes)
	}
}

// TestR326PBControlAnthropicBlankStillRemoved 是对照组：anthropic 目标的空白剔除语义
// （r270wc 锁定）在修复后保持不变。
func TestR326PBControlAnthropicBlankStillRemoved(t *testing.T) {
	doc, _ := r326pbEncode(t, "anthropic",
		`{"model":"claude-sonnet-4-5","max_tokens":64,"messages":[{"role":"user","content":"hi"}],"stop_sequences":[""," ","\t","END"," <done> ","\n\n"]}`,
		"anthropic")
	got := r326pbStopOf(doc)
	if !reflect.DeepEqual(got, []string{"END", " <done> ", "\n\n"}) {
		t.Fatalf("anthropic 空白剔除语义被改：got %#v", got)
	}
}
