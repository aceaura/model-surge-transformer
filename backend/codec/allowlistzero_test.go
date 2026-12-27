package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// TestAllowlistZeroMatchForbidsToolCallsInsteadOfForcing 覆盖 R6-R4：
// mode=required/Any 或 mode=auto 白名单零匹配时，四个出站都必须落 tool_choice=none，
// 绝不保留 required/any 强迫调用被排除工具，也不回写 Raw allowed_tools。
func TestAllowlistZeroMatchForbidsToolCallsInsteadOfForcing(t *testing.T) {
	for _, mode := range []ir.ToolChoiceMode{ir.ToolChoiceAny, ir.ToolChoiceAuto} {
		for _, out := range outboundNames() {
			req := allowlistFixture([]string{"ghost"}, mode)
			// 故意残留 Raw 验证防御性清理
			req.ToolChoice.Raw = json.RawMessage(`{"type":"allowed_tools"}`)
			req.ToolChoice.RawFamily = codec.ProtocolChatCompletions
			notes := codec.ShapeRequest(req, out, capsOf(t, out))
			if req.ToolChoice == nil || req.ToolChoice.Mode != ir.ToolChoiceNone {
				t.Fatalf("mode=%s out=%s ToolChoice=%+v, want none", mode, out, req.ToolChoice)
			}
			if len(req.ToolChoice.AllowedTools) != 0 || len(req.ToolChoice.Raw) != 0 || req.ToolChoice.RawFamily != "" {
				t.Fatalf("mode=%s out=%s 残留 AllowedTools/Raw: %+v", mode, out, req.ToolChoice)
			}
			joined := strings.Join(notes, "; ")
			if !strings.Contains(joined, "could not enforce the tool allowlist of 1 name(s)") {
				t.Errorf("out=%s 缺 loss 注记: %s", out, joined)
			}

			// 同 IR 经编码器落线上 JSON 校验
			irReq := allowlistFixture([]string{"ghost"}, mode)
			body := string(mustEncodeOut(t, out, irReq))
			switch out {
			case codec.ProtocolAnthropic:
				if !strings.Contains(body, `"tool_choice":{"type":"none"}`) || strings.Contains(body, `"type":"any"`) {
					t.Errorf("anthropic 出站错: %s", body)
				}
			case codec.ProtocolChatCompletions, codec.ProtocolResponses:
				if !strings.Contains(body, `"tool_choice":"none"`) ||
					strings.Contains(body, `"tool_choice":"required"`) || strings.Contains(body, `"allowed_tools"`) {
					t.Errorf("%s 出站错: %s", out, body)
				}
			case codec.ProtocolGemini:
				if !strings.Contains(body, `"mode":"NONE"`) || strings.Contains(body, `"mode":"ANY"`) {
					t.Errorf("gemini 出站错: %s", body)
				}
			}
		}
	}
}

func mustEncodeOut(t *testing.T, proto string, req *ir.Request) []byte {
	t.Helper()
	oc, _ := codec.Outbound(proto)
	b, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("%s EncodeRequest: %v", proto, err)
	}
	return b
}

// TestAllowlistPositiveControlAndInvalidMode 锁定正对照（匹配成功行为不变）与
// 非法 mode 入站 400（不静默当 auto）。
func TestAllowlistPositiveControlAndInvalidMode(t *testing.T) {
	chatIn, _ := codec.Inbound(codec.ProtocolChatCompletions)
	respIn, _ := codec.Inbound(codec.ProtocolResponses)

	for _, badMode := range []string{"any", "bogus"} {
		cb := `{"model":"m","messages":[{"role":"user","content":"hi"}],"tool_choice":` +
			`{"type":"allowed_tools","allowed_tools":{"mode":"` + badMode + `","tools":[{"type":"function","function":{"name":"f"}}]}}}`
		_, err := chatIn.DecodeRequest([]byte(cb))
		irErr, ok := err.(*ir.Error)
		if err == nil || !ok || irErr.StatusCode != 400 {
			t.Fatalf("Chat bad mode %q 应返回 400 ir.Error，实得 %v", badMode, err)
		}

		rb := `{"model":"m","input":"hi","tool_choice":` +
			`{"type":"allowed_tools","mode":"` + badMode + `","tools":[{"type":"function","name":"f"}]}}`
		_, err = respIn.DecodeRequest([]byte(rb))
		irErr, ok = err.(*ir.Error)
		if err == nil || !ok || irErr.StatusCode != 400 {
			t.Fatalf("Responses bad mode %q 应返回 400 ir.Error，实得 %v", badMode, err)
		}
	}

	// 正对照：mode=required 白名单匹配 f -> Anthropic any + 只声明 f；Chat required
	pos := decodeVia(t, codec.ProtocolChatCompletions,
		`{"model":"m","messages":[{"role":"user","content":"hi"}],`+
			`"tools":[{"type":"function","function":{"name":"f","parameters":{"type":"object"}}},`+
			`{"type":"function","function":{"name":"g","parameters":{"type":"object"}}}],`+
			`"tool_choice":{"type":"allowed_tools","allowed_tools":{"mode":"required",`+
			`"tools":[{"type":"function","function":{"name":"f"}}]}}}`)
	ma := encodeMap(t, codec.ProtocolAnthropic, pos)
	if ma["tool_choice"].(map[string]any)["type"] != "any" || len(ma["tools"].([]any)) != 1 {
		t.Fatalf("正对照 Anthropic 错: %v", ma)
	}
	mc := encodeMap(t, codec.ProtocolChatCompletions, pos)
	if mc["tool_choice"] != "required" || len(mc["tools"].([]any)) != 1 {
		t.Fatalf("正对照 Chat 错: %v", mc)
	}
}
