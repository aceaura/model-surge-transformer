package transformer_test

import (
	"encoding/json"
	"strings"
	"testing"

	transformer "github.com/aceaura/model-surge-transformer/backend"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestEncodeFromRunsSanitizeToolPairing(t *testing.T) {
	tr, err := transformer.New()
	if err != nil {
		t.Fatal(err)
	}
	// 模拟 F-01 PoC P2：相邻两条 user → assistant tool_use → 插入的 user → tool 结果，
	// 工具名带空格与点号 weather.get current，tool_choice 指定该工具。
	raw := `{
	  "model":"claude-src",
	  "max_tokens":256,
	  "tools":[{"name":"weather.get current","input_schema":{"type":"object"}}],
	  "tool_choice":{"type":"tool","name":"weather.get current"},
	  "messages":[
	    {"role":"user","content":"订单 10086"},
	    {"role":"user","content":"3 件退货"},
	    {"role":"assistant","content":[{"type":"tool_use","id":"call_1","name":"weather.get current","input":{"city":"北京"}}]},
	    {"role":"user","content":"插一句"},
	    {"role":"user","content":[{"type":"tool_result","tool_use_id":"call_1","content":"晴"}]}
	  ]
	}`
	dec, err := tr.DecodeRequest(codec.ProtocolAnthropic, []byte(raw))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	before, _ := json.Marshal(dec.Request)

	res, err := tr.EncodeRequestFrom(codec.ProtocolAnthropic, dec.Request, transformer.Target{
		Protocol: codec.ProtocolAnthropic, NativeModel: "claude-dst",
	})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	after, _ := json.Marshal(dec.Request)
	if string(before) != string(after) {
		t.Fatal("EncodeRequestFrom mutated caller's IR")
	}

	var wire struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
		ToolChoice map[string]any `json:"tool_choice"`
		Messages   []struct {
			Role    string `json:"role"`
			Content []struct {
				Type      string `json:"type"`
				Text      string `json:"text"`
				Name      string `json:"name"`
				ToolUseID string `json:"tool_use_id"`
			} `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(res.Body, &wire); err != nil {
		t.Fatalf("unmarshal wire: %v", err)
	}
	// IR 交集保留 '.'（Gemini 合法），但 Anthropic 出站工具名限 ^[a-zA-Z0-9_-]{1,64}$，
	// 由 ShapeRequest 再收敛为 '_'，并同步 tool_choice 与历史 tool_use.name（R9-12a）。
	if len(wire.Tools) != 1 || wire.Tools[0].Name != "weather_get_current" {
		t.Fatalf("wire tool name not sanitized: %s", res.Body)
	}
	if wire.ToolChoice["name"] != "weather_get_current" {
		t.Fatalf("wire tool_choice not synced: %v", wire.ToolChoice)
	}
	for i := 1; i < len(wire.Messages); i++ {
		if wire.Messages[i].Role == wire.Messages[i-1].Role {
			t.Fatalf("adjacent same role at %d: %s", i, res.Body)
		}
	}
	// 找 assistant tool_use 与紧随的 user tool_result。
	foundPair := false
	for i, m := range wire.Messages {
		if m.Role != "assistant" {
			continue
		}
		for _, b := range m.Content {
			if b.Type == "tool_use" {
				if b.Name != "weather_get_current" {
					t.Fatalf("historical tool_use name = %q", b.Name)
				}
				if i+1 >= len(wire.Messages) || wire.Messages[i+1].Role != "user" {
					t.Fatalf("tool_use not immediately followed by user: %s", res.Body)
				}
				okResult := false
				for _, rb := range wire.Messages[i+1].Content {
					if rb.Type == "tool_result" && rb.ToolUseID == "call_1" {
						okResult = true
					}
				}
				if !okResult {
					t.Fatalf("expected tool_result right after tool_use: %s", res.Body)
				}
				foundPair = true
			}
		}
	}
	if !foundPair {
		t.Fatalf("tool_use missing from output: %s", res.Body)
	}
}

func TestDecodeNotesReportedExactlyOnce(t *testing.T) {
	tr, err := transformer.New()
	if err != nil {
		t.Fatal(err)
	}
	// Gemini cachedContent 在 IR 无对应槽位，入站会产生一条确定的 DecodeNotes。
	body := []byte(`{"cachedContent":"cachedContents/abc","contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)

	dec, err := tr.DecodeRequest(codec.ProtocolGemini, body)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(dec.Request.DecodeNotes) != 0 {
		t.Fatalf("facade DecodeRequest must drain DecodeNotes, got %v", dec.Request.DecodeNotes)
	}
	countDecodeNote := func(diags []codec.Diagnostic) int {
		n := 0
		for _, d := range diags {
			if strings.Contains(d.Reason, "cachedContent") && strings.Contains(d.Reason, "dropped") {
				n++
				if d.Stage != codec.StageDecodeRequest {
					t.Fatalf("cachedContent note has wrong stage: %+v", d)
				}
			}
		}
		return n
	}
	if countDecodeNote(dec.Diagnostics) != 1 {
		t.Fatalf("expected 1 cachedContent decode diagnostic, got %+v", dec.Diagnostics)
	}
	enc, err := tr.EncodeRequestFrom(codec.ProtocolGemini, dec.Request, transformer.Target{
		Protocol: codec.ProtocolChatCompletions, NativeModel: "gpt-x",
	})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if n := countDecodeNote(enc.Diagnostics); n != 0 {
		t.Fatalf("facade path double-reported decode note in encode diagnostics: %+v", enc.Diagnostics)
	}

	// 绕过门面直接调 InboundCodec.DecodeRequest 的裸路径：EncodeRequestFrom 仍应
	// 上报一次、按 StageDecodeRequest 归位，且不修改调用方传入的 IR。
	ic, ok := codec.Inbound(codec.ProtocolGemini)
	if !ok {
		t.Fatal("gemini inbound not registered")
	}
	bare, err := ic.DecodeRequest(body)
	if err != nil || len(bare.DecodeNotes) == 0 {
		t.Fatalf("bare decode expected DecodeNotes, got %v / %v", bare.DecodeNotes, err)
	}
	enc2, err := tr.EncodeRequestFrom(codec.ProtocolGemini, bare, transformer.Target{
		Protocol: codec.ProtocolChatCompletions, NativeModel: "gpt-x",
	})
	if err != nil {
		t.Fatalf("bare encode: %v", err)
	}
	if countDecodeNote(enc2.Diagnostics) != 1 {
		t.Fatalf("bare path lost or duplicated decode note: %+v", enc2.Diagnostics)
	}
	if len(bare.DecodeNotes) == 0 {
		t.Fatal("EncodeRequestFrom must not drain caller's original IR DecodeNotes")
	}

	// Strict 下配对清洗导致的工具删除（loss）必须拒绝。
	strict, _ := transformer.New(transformer.WithStrict(true))
	unanswered := &ir.Request{
		Model: "m",
		Tools: []ir.Tool{{Name: "grep"}},
		Messages: []ir.Message{
			{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}},
			{Role: ir.RoleAssistant, Content: []ir.Block{
				{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "u9", Name: "grep", Input: "{}"}},
			}},
		},
	}
	if _, err := strict.EncodeRequestFrom("", unanswered, transformer.Target{
		Protocol: codec.ProtocolAnthropic, NativeModel: "claude-x",
	}); err == nil {
		t.Fatal("Strict must reject lossy drop of unanswered tool_use")
	}
}
