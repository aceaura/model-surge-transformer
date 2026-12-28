// Placement: backend/codec/r428s2a_ctxmgmt_shell_test.go
// Package: codec_test
// Run from backend/: go test ./codec -run '^TestR428S2A' -count=1 -v
//
// context_management 的语义完全由 edits 列表承载：{"edits":[]} / {"edits":null}
// 这类「仅含空 edits 列表」的壳与顶层 {} / null 一样等于「没请求任何裁剪」，
// 跨族丢弃不损失信息，不得报「requested context management ... dropped」假阳性
// 注记（emptycontainerloss_test 自述不变量：注记当且仅当真实丢弃，误报与漏报
// 同为缺口）。实载荷（edits 非空、或壳外还带别的键）照旧报损；顶层空形静默、
// 同族原文透传与 beta 令牌补齐行为不变。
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

var r428s2aForeign = []string{codec.ProtocolChatCompletions, codec.ProtocolResponses, codec.ProtocolGemini}

func r428s2aReq(cm string) *ir.Request {
	req := &ir.Request{Model: "m", MaxTokens: 10,
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}}}
	if cm != "" {
		req.ContextManagement = json.RawMessage(cm)
	}
	return req
}

func r428s2aNotes(t *testing.T, req *ir.Request, name string) string {
	t.Helper()
	oc, ok := codec.Outbound(name)
	if !ok {
		t.Fatalf("outbound %q not registered", name)
	}
	return strings.Join(codec.DescribeLossy(req, name, oc.Caps()), "; ")
}

// 核心：仅含空 edits 列表的壳（含空白变体与 edits:null）跨族一律静默。
func TestR428S2AEmptyEditsShellSilent(t *testing.T) {
	for _, raw := range []string{`{"edits":[]}`, `{"edits":null}`, `{ "edits" : [ ] }`, `{"edits":[ ]}`} {
		req := r428s2aReq(raw)
		for _, name := range r428s2aForeign {
			if got := r428s2aNotes(t, req, name); strings.Contains(got, "context_management") {
				t.Errorf("context_management=%s 在 %s 被误报丢弃：%q", raw, name, got)
			}
		}
	}
}

// 对照：edits 非空的实载荷仍须照实报出（修的是假阳性，不是把注记关掉）。
func TestR428S2APopulatedEditsStillDropped(t *testing.T) {
	for _, raw := range []string{
		`{"edits":[{"type":"clear_tool_uses_20250919"}]}`,
		`{"edits":[{"type":"clear_thinking_20251015","keep":{"type":"last_n_turns","value":2}}]}`,
	} {
		req := r428s2aReq(raw)
		for _, name := range r428s2aForeign {
			if got := r428s2aNotes(t, req, name); !strings.Contains(got, "no context-editing slot") {
				t.Errorf("%s 实载荷 context_management=%s 未报丢弃：%q", name, raw, got)
			}
		}
	}
}

// 对照：edits 为空但壳外还带别的键（未知内容）按真载荷保守报出，不可漏。
func TestR428S2AShellWithSiblingKeyStillDropped(t *testing.T) {
	req := r428s2aReq(`{"edits":[],"trigger":{"type":"input_tokens","value":5000}}`)
	for _, name := range r428s2aForeign {
		if got := r428s2aNotes(t, req, name); !strings.Contains(got, "no context-editing slot") {
			t.Errorf("%s 带兄弟键的壳未保守报损：%q", name, got)
		}
	}
}

// 对照：顶层空形（{} / { } / null）静默行为不变。
func TestR428S2ATopLevelEmptyStillSilent(t *testing.T) {
	for _, raw := range []string{`{}`, `{ }`, `null`} {
		req := r428s2aReq(raw)
		for _, name := range r428s2aForeign {
			if got := r428s2aNotes(t, req, name); strings.Contains(got, "context_management") {
				t.Errorf("context_management=%s 在 %s 被误报丢弃：%q", raw, name, got)
			}
		}
	}
}

// 对照：同族原文透传与 beta 令牌补齐不受判空精修影响——空壳与实载荷都原样
// 回写、都补齐 context-management beta 令牌，anthropic 自家不报注记。
func TestR428S2ASameFamilyPassthroughUnchanged(t *testing.T) {
	ic, ok := codec.Inbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("anthropic inbound not registered")
	}
	oc, _ := codec.Outbound(codec.ProtocolAnthropic)
	for _, raw := range []string{`{"edits":[]}`, `{"edits":[{"type":"clear_tool_uses_20250919"}]}`} {
		body := `{"model":"m","max_tokens":10,"messages":[{"role":"user","content":"hi"}],"context_management":` + raw + `}`
		req, err := ic.DecodeRequest([]byte(body))
		if err != nil {
			t.Fatalf("DecodeRequest(%s): %v", raw, err)
		}
		if string(req.ContextManagement) != raw {
			t.Errorf("同族解码原文漂移：got %s want %s", req.ContextManagement, raw)
		}
		out, err := oc.EncodeRequest(req)
		if err != nil {
			t.Fatalf("EncodeRequest: %v", err)
		}
		if !strings.Contains(string(out), `"context_management":`+raw) {
			t.Errorf("同族出站未原文回写 %s：%s", raw, out)
		}
		hdrs := codec.RequestDeclarationHeaders(codec.Declarations{}, oc, req)
		if !strings.Contains(hdrs["anthropic-beta"], "context-management-2025-06-27") {
			t.Errorf("beta 令牌未补齐（%s）：%v", raw, hdrs)
		}
		if got := r428s2aNotes(t, req, codec.ProtocolAnthropic); strings.Contains(got, "context_management") {
			t.Errorf("anthropic 自家误报（%s）：%q", raw, got)
		}
	}
}