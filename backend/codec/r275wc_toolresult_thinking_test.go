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
)

const (
	r275wcThinkText  = "let me reason about the tool output"
	r275wcResultText = "found 3 documents"
	r275wcSig        = "sig-wx-01"
)

func r275wcAnthropicBody(innerContent string) string {
	return `{"model":"claude-sonnet-4-5","max_tokens":1024,"messages":[` +
		`{"role":"assistant","content":[{"type":"tool_use","id":"toolu_01WxYzAbCd","name":"search_docs","input":{"q":"surge"}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_01WxYzAbCd","content":` + innerContent + `}]}]}`
}

func r275wcEncode(t *testing.T, target, model, body string) ([]byte, []string, error) {
	t.Helper()
	in, ok := codec.Inbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("anthropic inbound not registered")
	}
	req, err := in.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("decode anthropic request: %v", err)
	}
	req.Model = model
	out, ok := codec.Outbound(target)
	if !ok {
		t.Fatalf("%s outbound not registered", target)
	}
	le, ok := out.(codec.LossyEncoder)
	if !ok {
		t.Fatalf("%s outbound not LossyEncoder", target)
	}
	b, notes, err := le.EncodeRequestLossy(req)
	if err != nil {
		return nil, notes, err
	}
	b2, err := out.EncodeRequest(req)
	if err != nil {
		t.Fatalf("%s EncodeRequest failed while lossy succeeded: %v", target, err)
	}
	if string(b) != string(b2) {
		t.Errorf("%s lossy and non-lossy bytes differ:\n%s\n%s", target, b, b2)
	}
	return b, notes, nil
}

func TestR275WCToolResultThinkingChatCrossFamily(t *testing.T) {
	inner := `[{"type":"thinking","thinking":"` + r275wcThinkText + `","signature":"` + r275wcSig + `"},{"type":"text","text":"` + r275wcResultText + `"}]`
	b, notes, err := r275wcEncode(t, codec.ProtocolChatCompletions, "gpt-4.1", r275wcAnthropicBody(inner))
	if err != nil {
		t.Fatalf("chat encode must not fail on tool result thinking block: %v", err)
	}
	var wire struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(b, &wire); err != nil {
		t.Fatalf("unmarshal chat wire: %v", err)
	}
	found := false
	for _, m := range wire.Messages {
		if m.Role == "tool" {
			s := string(m.Content)
			if strings.Contains(s, r275wcThinkText) && strings.Contains(s, r275wcResultText) {
				found = true
			}
		}
	}
	if !found {
		t.Errorf("chat role=tool content missing folded thinking or result text: %s", b)
	}
	if strings.Contains(string(b), r275wcSig) {
		t.Errorf("thinking signature leaked into chat tool message: %s", b)
	}
	if !strings.Contains(strings.Join(notes, "\n"), "tool result thinking") {
		t.Errorf("expected loss note about tool result thinking folding, got %v", notes)
	}
}

func TestR275WCToolResultThinkingResponsesCrossFamily(t *testing.T) {
	inner := `[{"type":"thinking","thinking":"` + r275wcThinkText + `","signature":"` + r275wcSig + `"},{"type":"text","text":"` + r275wcResultText + `"}]`
	b, notes, err := r275wcEncode(t, codec.ProtocolResponses, "gpt-4.1", r275wcAnthropicBody(inner))
	if err != nil {
		t.Fatalf("responses encode err: %v", err)
	}
	var wire struct {
		Input []struct {
			Type   string `json:"type"`
			Output string `json:"output"`
		} `json:"input"`
	}
	if err := json.Unmarshal(b, &wire); err != nil {
		t.Fatalf("unmarshal responses wire: %v", err)
	}
	found := false
	for _, it := range wire.Input {
		if it.Type == "function_call_output" &&
			strings.Contains(it.Output, r275wcThinkText) && strings.Contains(it.Output, r275wcResultText) {
			found = true
		}
	}
	if !found {
		t.Errorf("function_call_output lost thinking text: %s", b)
	}
	if strings.Contains(string(b), r275wcSig) {
		t.Errorf("thinking signature leaked into responses wire: %s", b)
	}
	if !strings.Contains(strings.Join(notes, "\n"), "tool result thinking") {
		t.Errorf("expected loss note about tool result thinking folding, got %v", notes)
	}
}

func TestR275WCToolResultThinkingGeminiCrossFamily(t *testing.T) {
	inner := `[{"type":"thinking","thinking":"` + r275wcThinkText + `","signature":"` + r275wcSig + `"},{"type":"text","text":"` + r275wcResultText + `"}]`
	b, notes, err := r275wcEncode(t, codec.ProtocolGemini, "gemini-2.5-pro", r275wcAnthropicBody(inner))
	if err != nil {
		t.Fatalf("gemini encode err: %v", err)
	}
	var wire struct {
		Contents []struct {
			Parts []struct {
				FunctionResponse *struct {
					Response map[string]any `json:"response"`
				} `json:"functionResponse"`
			} `json:"parts"`
		} `json:"contents"`
	}
	if err := json.Unmarshal(b, &wire); err != nil {
		t.Fatalf("unmarshal gemini wire: %v", err)
	}
	found := false
	for _, c := range wire.Contents {
		for _, p := range c.Parts {
			if p.FunctionResponse != nil {
				raw, _ := json.Marshal(p.FunctionResponse.Response)
				if strings.Contains(string(raw), r275wcThinkText) && strings.Contains(string(raw), r275wcResultText) {
					found = true
				}
			}
		}
	}
	if !found {
		t.Errorf("gemini functionResponse.response lost thinking text: %s", b)
	}
	if strings.Contains(string(b), r275wcSig) {
		t.Errorf("thinking signature leaked into gemini wire: %s", b)
	}
	if !strings.Contains(strings.Join(notes, "\n"), "tool result thinking") {
		t.Errorf("expected loss note about tool result thinking folding, got %v", notes)
	}
}

func TestR275WCToolResultPlainAndErrorChatControl(t *testing.T) {
	body := `{"model":"claude-sonnet-4-5","max_tokens":1024,"messages":[` +
		`{"role":"assistant","content":[{"type":"tool_use","id":"toolu_01WxYzAbCd","name":"search_docs","input":{"q":"surge"}},` +
		`{"type":"tool_use","id":"toolu_01Q7Rm2LpK9v","name":"search_docs","input":{"q":"other"}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_01WxYzAbCd","content":[{"type":"text","text":"` + r275wcResultText + `"}]},` +
		`{"type":"tool_result","tool_use_id":"toolu_01Q7Rm2LpK9v","is_error":true,"content":[{"type":"text","text":"boom failed"}]}]}]}`
	b, notes, err := r275wcEncode(t, codec.ProtocolChatCompletions, "gpt-4.1", body)
	if err != nil {
		t.Fatalf("chat encode plain tool results err: %v", err)
	}
	var wire struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(b, &wire); err != nil {
		t.Fatalf("unmarshal chat wire: %v", err)
	}
	var got []string
	for _, m := range wire.Messages {
		if m.Role == "tool" {
			got = append(got, m.Content)
		}
	}
	if len(got) != 2 || got[0] != r275wcResultText || got[1] != "[tool error] boom failed" {
		t.Errorf("plain/error tool content changed: %v (body=%s)", got, b)
	}
	if strings.Contains(strings.Join(notes, "\n"), "tool result thinking") {
		t.Errorf("unexpected tool result thinking note on plain tool result: %v", notes)
	}
}

func TestR275WCToolResultThinkingAnthropicPassthroughControl(t *testing.T) {
	inner := `[{"type":"thinking","thinking":"` + r275wcThinkText + `","signature":"` + r275wcSig + `"},{"type":"text","text":"` + r275wcResultText + `"}]`
	b, _, err := r275wcEncode(t, codec.ProtocolAnthropic, "claude-sonnet-4-5", r275wcAnthropicBody(inner))
	if err != nil {
		t.Fatalf("anthropic encode err: %v", err)
	}
	var wire struct {
		Messages []struct {
			Content []struct {
				Type    string `json:"type"`
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(b, &wire); err != nil {
		t.Fatalf("unmarshal anthropic wire: %v", err)
	}
	var texts []string
	for _, m := range wire.Messages {
		for _, blk := range m.Content {
			if blk.Type == "tool_result" {
				for _, ib := range blk.Content {
					if ib.Type != "text" {
						t.Errorf("anthropic tool_result inner block not text: %s", ib.Type)
					}
					texts = append(texts, ib.Text)
				}
			}
		}
	}
	joined := strings.Join(texts, "\n")
	if !strings.Contains(joined, r275wcThinkText) || !strings.Contains(joined, r275wcResultText) {
		t.Errorf("anthropic native tool result lost text: %s", b)
	}
}
