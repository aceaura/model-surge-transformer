package codec_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r86ToolUseBlock() ir.Block {
	return ir.Block{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "t1", Name: "ping", Input: `{"x":1}`}}
}

func r86ToolResultBlock() ir.Block {
	return ir.Block{Type: ir.BlockToolResult, ToolResult: &ir.ToolResult{ToolUseID: "t1", Content: []ir.Block{{Type: ir.BlockText, Text: "ok"}}}}
}

func TestR86AnthropicThinkingDroppedWhenToolUseHasNoReplay(t *testing.T) {
	out, _ := codec.Outbound(codec.ProtocolAnthropic)
	temp := 0.6
	req := &ir.Request{
		Model:       "claude-sonnet-4-5",
		MaxTokens:   8192,
		Temperature: &temp,
		Thinking:    &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), BudgetTokens: 2048},
		Messages: []ir.Message{
			{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "run"}}},
			{Role: ir.RoleAssistant, Content: []ir.Block{{Type: ir.BlockText, Text: "checking"}, r86ToolUseBlock()}},
			{Role: ir.RoleUser, Content: []ir.Block{r86ToolResultBlock()}},
		},
	}
	b, notes, err := out.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := out.EncodeRequest(req)
	if err != nil || !bytes.Equal(plain, b) {
		t.Fatalf("EncodeRequest mismatch: err=%v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if _, has := m["thinking"]; has {
		t.Fatalf("thinking must be omitted, got %s", b)
	}
	if m["temperature"] != 0.6 {
		t.Errorf("temperature should be preserved once thinking is off, got %v", m["temperature"])
	}
	if !strings.Contains(strings.Join(notes, "\n"), "dropped thinking") {
		t.Errorf("expected dropped thinking note, got %v", notes)
	}
	// 调用方 IR 不变。
	if req.Thinking == nil || !req.Thinking.On() || req.Thinking.BudgetTokens != 2048 {
		t.Errorf("caller Thinking mutated: %+v", req.Thinking)
	}
}

func TestR86AnthropicThinkingKeptWhenToolUseHasThinking(t *testing.T) {
	out, _ := codec.Outbound(codec.ProtocolAnthropic)
	req := &ir.Request{
		Model:     "claude-sonnet-4-5",
		MaxTokens: 8192,
		Thinking:  &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), BudgetTokens: 2048},
		Messages: []ir.Message{
			{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "run"}}},
			{Role: ir.RoleAssistant, Content: []ir.Block{
				{Type: ir.BlockThinking, Thinking: &ir.Thinking{Text: "ponder", Signature: "sig-valid", SignatureFrom: codec.ProtocolAnthropic}},
				r86ToolUseBlock(),
			}},
			{Role: ir.RoleUser, Content: []ir.Block{r86ToolResultBlock()}},
		},
	}
	b, notes, err := out.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"type":"enabled"`) || !strings.Contains(string(b), `"thinking":"ponder"`) {
		t.Fatalf("thinking and replay block should survive: %s", b)
	}
	for _, n := range notes {
		if strings.HasPrefix(n, "dropped thinking ") {
			t.Errorf("unexpected drop note: %s", n)
		}
	}
}

func TestR86AnthropicThinkingGuardKeepsOtherTurnThinking(t *testing.T) {
	out, _ := codec.Outbound(codec.ProtocolAnthropic)
	// 前一轮 assistant 带有效思考块、最后一条带 tool_use 的 assistant 缺思考块：
	// 关掉 thinking 会触发 "When thinking is disabled, an assistant message
	// cannot contain thinking"，故必须保留（LiteLLM #18926 反向守卫）。
	req := &ir.Request{
		Model:     "claude-sonnet-4-5",
		MaxTokens: 8192,
		Thinking:  &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), BudgetTokens: 2048},
		Messages: []ir.Message{
			{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "u1"}}},
			{Role: ir.RoleAssistant, Content: []ir.Block{
				{Type: ir.BlockThinking, Thinking: &ir.Thinking{Text: "step1", Signature: "sig1"}},
				{Type: ir.BlockText, Text: "a1"},
			}},
			{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "u2"}}},
			{Role: ir.RoleAssistant, Content: []ir.Block{r86ToolUseBlock()}},
			{Role: ir.RoleUser, Content: []ir.Block{r86ToolResultBlock()}},
		},
	}
	b, _, err := out.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"type":"enabled"`) {
		t.Fatalf("thinking must stay on when another assistant turn emits thinking: %s", b)
	}
}

func TestR86AnthropicAdaptiveThinkingNotDroppedOnMissingReplay(t *testing.T) {
	out, _ := codec.Outbound(codec.ProtocolAnthropic)
	req := &ir.Request{
		Model:     "claude-sonnet-4-6",
		MaxTokens: 4096,
		Thinking:  &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Adaptive: true},
		Messages: []ir.Message{
			{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "u"}}},
			{Role: ir.RoleAssistant, Content: []ir.Block{r86ToolUseBlock()}},
			{Role: ir.RoleUser, Content: []ir.Block{r86ToolResultBlock()}},
		},
	}
	b, _, err := out.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"type":"adaptive"`) {
		t.Fatalf("adaptive thinking is exempt from replay requirement: %s", b)
	}
}

func TestR86AnthropicThinkingEmptyShellDoesNotCountAsReplay(t *testing.T) {
	out, _ := codec.Outbound(codec.ProtocolAnthropic)
	req := &ir.Request{
		Model:     "claude-sonnet-4-5",
		MaxTokens: 8192,
		Thinking:  &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), BudgetTokens: 2048},
		Messages: []ir.Message{
			{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "u"}}},
			{Role: ir.RoleAssistant, Content: []ir.Block{
				// 正文空且签名是异族的（会被 ForeignSignature 剥掉），编码器把它当空壳跳过。
				{Type: ir.BlockThinking, Thinking: &ir.Thinking{Text: "", Signature: "foreign-sig", SignatureFrom: codec.ProtocolChatCompletions}},
				r86ToolUseBlock(),
			}},
			{Role: ir.RoleUser, Content: []ir.Block{r86ToolResultBlock()}},
		},
	}
	b, _, err := out.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"thinking"`) {
		t.Fatalf("empty-shell thinking block is dropped by encoder, so param must drop too: %s", b)
	}
}
