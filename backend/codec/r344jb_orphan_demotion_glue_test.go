// Placement: backend/codec/r344jb_orphan_demotion_glue_test.go
// Package:   codec_test
//
// R344JB (W30 Lane B): 孤儿 tool_result 被 ir.Sanitize 的 demoteToText 降级成文本块后，
// 若与同一条消息里客户端写的文本块相邻，Chat Completions 的全文本收敛（encodeContent
// 把相邻文本块直接拼成一个字符串）会把两段语义不同的文字粘成一团：
// 「result-text」+「follow」→「result-textfollow」。mergeAdjacentRoles 只在跨消息合并
// 边界插分隔块，消息内部由降级合成出来的文本块与客户端文本块之间没有分隔——而这段
// 降级文本是合成块（不是客户端写的相邻文本），按本仓「合成分界须分隔」的同款纪律
// （mergeAdjacentRoles 注释）应当与邻接文本隔开。修复：demoteToText 合成的标注文本
// 以空行边界包裹，使其在 chat 收敛时不与前后客户端文本粘连；该边界与
// needsTextSeparator 的「已以空白结尾/开头则不再插」判据自然复合，不会双重分隔。
package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	transformer "github.com/aceaura/model-surge-transformer/backend"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r344jbText(s string) ir.Block { return ir.Block{Type: ir.BlockText, Text: s} }

func r344jbOrphan(id, content string) ir.Block {
	return ir.Block{Type: ir.BlockToolResult, ToolResult: &ir.ToolResult{
		ToolUseID: id, Content: []ir.Block{r344jbText(content)},
	}}
}

func r344jbChatContent(t *testing.T, req *ir.Request) string {
	t.Helper()
	tr, err := transformer.New()
	if err != nil {
		t.Fatal(err)
	}
	res, err := tr.EncodeRequestFrom(codec.ProtocolChatCompletions, req,
		transformer.Target{Protocol: codec.ProtocolChatCompletions, NativeModel: req.Model})
	if err != nil {
		t.Fatalf("chat encode: %v", err)
	}
	var m struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(res.Body, &m); err != nil {
		t.Fatal(err)
	}
	var sb strings.Builder
	for _, msg := range m.Messages {
		var s string
		if json.Unmarshal(msg.Content, &s) == nil {
			sb.WriteString(s)
		}
	}
	return sb.String()
}

// TestR344JBOrphanDemotionChatNoGlue 锁定：孤儿 tool_result 降级文本不得与同消息
// 后续客户端文本在 chat 收敛时粘连。
func TestR344JBOrphanDemotionChatNoGlue(t *testing.T) {
	req := &ir.Request{
		Model: "gpt-4o",
		Messages: []ir.Message{
			{Role: ir.RoleUser, Content: []ir.Block{r344jbText("hi")}},
			{Role: ir.RoleUser, Content: []ir.Block{r344jbOrphan("toolu_01WxYzAbCd", "result-text"), r344jbText("follow")}},
		},
	}
	content := r344jbChatContent(t, req)
	if strings.Contains(content, "result-textfollow") {
		t.Errorf("orphan demoted text glued with following client text: %q", content)
	}
	if !strings.Contains(content, "result-text") || !strings.Contains(content, "follow") {
		t.Errorf("orphan content or following text lost: %q", content)
	}
	if !strings.Contains(content, "[tool result for toolu_01WxYzAbCd]") {
		t.Errorf("orphan annotation lost: %q", content)
	}
}

// TestR344JBOrphanDemotionLeadingTextNoGlue 锁定：孤儿降级文本也不得与同消息
//
//	preceding 客户端文本粘连。
func TestR344JBOrphanDemotionLeadingTextNoGlue(t *testing.T) {
	req := &ir.Request{
		Model: "gpt-4o",
		Messages: []ir.Message{
			{Role: ir.RoleUser, Content: []ir.Block{r344jbText("before"), r344jbOrphan("toolu_01WxYzAbCd", "payload")}},
		},
	}
	content := r344jbChatContent(t, req)
	if strings.Contains(content, "before[tool result") {
		t.Errorf("orphan demoted text glued with preceding client text: %q", content)
	}
	if !strings.Contains(content, "before") || !strings.Contains(content, "payload") {
		t.Errorf("preceding text or orphan content lost: %q", content)
	}
}

// TestR344JBOrphanDemotionOtherTargetsKeepAnnotation 是正向对照：其余三族仍保留
// 孤儿降级标注与内容（修复不得改变它们的保全行为）。
func TestR344JBOrphanDemotionOtherTargetsKeepAnnotation(t *testing.T) {
	for _, target := range []string{codec.ProtocolAnthropic, codec.ProtocolResponses, codec.ProtocolGemini} {
		req := &ir.Request{
			Model: "claude-sonnet-4-5",
			Messages: []ir.Message{
				{Role: ir.RoleUser, Content: []ir.Block{r344jbText("hi")}},
				{Role: ir.RoleUser, Content: []ir.Block{r344jbOrphan("toolu_01WxYzAbCd", "result-text"), r344jbText("follow")}},
			},
		}
		tr, err := transformer.New()
		if err != nil {
			t.Fatal(err)
		}
		res, err := tr.EncodeRequestFrom("", req, transformer.Target{Protocol: target, NativeModel: req.Model})
		if err != nil {
			t.Fatalf("%s encode: %v", target, err)
		}
		if !strings.Contains(string(res.Body), "[tool result for toolu_01WxYzAbCd]") {
			t.Errorf("%s: orphan annotation lost: %s", target, res.Body)
		}
		if !strings.Contains(string(res.Body), "result-text") || !strings.Contains(string(res.Body), "follow") {
			t.Errorf("%s: orphan content or following text lost: %s", target, res.Body)
		}
	}
}
