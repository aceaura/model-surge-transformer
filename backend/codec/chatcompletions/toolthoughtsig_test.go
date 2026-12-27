package chatcompletions

import (
	"encoding/base64"
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func b64sig(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func TestToolUseFromCallThoughtSignatureCarriers(t *testing.T) {
	sigA := b64sig("gemini-sig-alpha")
	sigB := b64sig("gemini-sig-beta")

	cases := []struct {
		name       string
		raw        string
		wantID     string
		wantSig    string
		wantSigSet bool
	}{
		{
			name: "extra_content google preferred",
			raw: `{"id":"call_plain_1","type":"function","function":{"name":"f","arguments":"{}"},` +
				`"extra_content":{"google":{"thought_signature":"` + sigA + `"},"vertex":{"thought_signature":"` + sigB + `"}}}`,
			wantID: "call_plain_1", wantSig: sigA, wantSigSet: true,
		},
		{
			name: "extra_content vertex fallback",
			raw: `{"id":"call_plain_2","type":"function","function":{"name":"f","arguments":"{}"},` +
				`"extra_content":{"vertex":{"thought_signature":"` + sigB + `"}}}`,
			wantID: "call_plain_2", wantSig: sigB, wantSigSet: true,
		},
		{
			name: "top-level provider_specific_fields (LiteLLM)",
			raw: `{"id":"call_lite","type":"function","function":{"name":"f","arguments":"{}"},` +
				`"provider_specific_fields":{"thought_signature":"` + sigA + `"}}`,
			wantID: "call_lite", wantSig: sigA, wantSigSet: true,
		},
		{
			name: "function-level provider_specific_fields",
			raw: `{"id":"call_lite_fn","type":"function","function":{"name":"f","arguments":"{}",` +
				`"provider_specific_fields":{"thought_signature":"` + sigB + `"}}}`,
			wantID: "call_lite_fn", wantSig: sigB, wantSigSet: true,
		},
		{
			name:    "LiteLLM __thought__ id suffix valid base64",
			raw:     `{"id":"call_abc__thought__` + sigA + `","type":"function","function":{"name":"f","arguments":"{}"}}`,
			wantID:  "call_abc",
			wantSig: sigA, wantSigSet: true,
		},
		{
			name:    "explicit extra_content beats id suffix and id still stripped",
			raw:     `{"id":"call_abc__thought__` + sigB + `","type":"function","function":{"name":"f","arguments":"{}"},"extra_content":{"google":{"thought_signature":"` + sigA + `"}}}`,
			wantID:  "call_abc",
			wantSig: sigA, wantSigSet: true,
		},
		{
			name:   "__thought__ invalid base64 suffix stripped from id but not signature",
			raw:    `{"id":"call_abc__thought__not base64!!!","type":"function","function":{"name":"f","arguments":"{}"}}`,
			wantID: "call_abc",
		},
		{
			name:   "__thought__ foreign OpenAI gAAAA ciphertext rejected as gemini sig",
			raw:    `{"id":"call_abc__thought__gAAAAA==","type":"function","function":{"name":"f","arguments":"{}"}}`,
			wantID: "call_abc",
		},
		{
			name:   "foreign gAAAA in extra_content rejected",
			raw:    `{"id":"call_plain","type":"function","function":{"name":"f","arguments":"{}"},"extra_content":{"google":{"thought_signature":"gAAAAA=="}}}`,
			wantID: "call_plain",
		},
		{
			name:   "plain id with underscores is not misread as signature",
			raw:    `{"id":"my_tool_call_2026","type":"function","function":{"name":"f","arguments":"{}"}}`,
			wantID: "my_tool_call_2026",
		},
		{
			name: "malformed explicit provider_specific_fields falls back to valid id suffix",
			raw: `{"id":"call_abc__thought__` + sigA + `","type":"function","function":{"name":"f","arguments":"{}"},` +
				`"provider_specific_fields":{"thought_signature":123}}`,
			wantID: "call_abc", wantSig: sigA, wantSigSet: true,
		},
		{
			name:   "base64 with newline rejected",
			raw:    `{"id":"call_nl","type":"function","function":{"name":"f","arguments":"{}"},"extra_content":{"google":{"thought_signature":"c2ln\nYQ=="}}}`,
			wantID: "call_nl",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var wt wireToolCall
			if err := json.Unmarshal([]byte(tc.raw), &wt); err != nil {
				t.Fatalf("unmarshal wireToolCall: %v", err)
			}
			tu := toolUseFromCall(wt)
			if tu.ID != tc.wantID {
				t.Fatalf("ID = %q, want %q", tu.ID, tc.wantID)
			}
			if tu.Signature != tc.wantSig {
				t.Fatalf("Signature = %q, want %q", tu.Signature, tc.wantSig)
			}
			if tc.wantSigSet && tu.SignatureFrom != codec.ProtocolGemini {
				t.Fatalf("SignatureFrom = %q, want gemini", tu.SignatureFrom)
			}
			if !tc.wantSigSet && tu.SignatureFrom != "" {
				t.Fatalf("unexpected SignatureFrom %q when signature dropped", tu.SignatureFrom)
			}
		})
	}
}

func TestDecodeRequestCleansThoughtSuffixOnToolResultPairing(t *testing.T) {
	sig := b64sig("sig-pair")
	body := `{"model":"gemini-3-pro","messages":[` +
		`{"role":"user","content":"weather?"},` +
		`{"role":"assistant","tool_calls":[{"id":"callw1__thought__` + sig + `","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"SH\"}"}}]},` +
		`{"role":"tool","tool_call_id":"callw1__thought__` + sig + `","content":"sunny"}` +
		`]}`
	req, err := (inboundCodec{}).DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	var use *ir.ToolUse
	var res *ir.ToolResult
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.ToolUse != nil {
				use = b.ToolUse
			}
			if b.ToolResult != nil {
				res = b.ToolResult
			}
		}
	}
	if use == nil || res == nil {
		t.Fatalf("expected tool_use and tool_result in IR, got %+v", req.Messages)
	}
	if use.ID != "callw1" || use.Signature != sig || use.SignatureFrom != codec.ProtocolGemini {
		t.Fatalf("tool_use got id=%q sig=%q from=%q", use.ID, use.Signature, use.SignatureFrom)
	}
	if res.ToolUseID != use.ID {
		t.Fatalf("tool_result ToolUseID %q does not match cleaned tool_use ID %q", res.ToolUseID, use.ID)
	}
}

func TestDecodeResponseAndStreamCarryToolThoughtSignature(t *testing.T) {
	sigA := b64sig("resp-nonstream-sig")
	sigB := b64sig("resp-stream-sig")

	// 非流式响应解码
	rawResp := `{"id":"chatcmpl-1","object":"chat.completion","created":1,"model":"gemini-3-pro",` +
		`"choices":[{"index":0,"message":{"role":"assistant","content":null,"tool_calls":[` +
		`{"id":"call_a","type":"function","function":{"name":"fa","arguments":"{}"},"extra_content":{"google":{"thought_signature":"` + sigA + `"}}},` +
		`{"id":"call_b__thought__` + sigB + `","type":"function","function":{"name":"fb","arguments":"{}"}}` +
		`]},"finish_reason":"tool_calls"}]}`
	resp, err := DecodeResponse([]byte(rawResp))
	if err != nil {
		t.Fatalf("DecodeResponse: %v", err)
	}
	if len(resp.Content) != 2 || resp.Content[0].ToolUse == nil || resp.Content[1].ToolUse == nil {
		t.Fatalf("unexpected response content: %+v", resp.Content)
	}
	if resp.Content[0].ToolUse.Signature != sigA || resp.Content[0].ToolUse.ID != "call_a" {
		t.Fatalf("non-stream first call sig/id wrong: %+v", resp.Content[0].ToolUse)
	}
	if resp.Content[1].ToolUse.Signature != sigB || resp.Content[1].ToolUse.ID != "call_b" ||
		resp.Content[1].ToolUse.SignatureFrom != codec.ProtocolGemini {
		t.Fatalf("non-stream second call __thought__ sig/id wrong: %+v", resp.Content[1].ToolUse)
	}

	// 流式响应解码：首片带 extra_content 签名与 __thought__ id，兄弟 call 不带签名不强塞
	d := newStreamDecoder()
	frames := []string{
		`{"id":"c1","object":"chat.completion.chunk","created":1,"model":"gemini-3-pro","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_s1__thought__` + b64sig("ignored-if-explicit") + `","type":"function","function":{"name":"fa","arguments":""},"extra_content":{"google":{"thought_signature":"` + sigB + `"}}}]}}]}`,
		`{"id":"c1","object":"chat.completion.chunk","created":1,"model":"gemini-3-pro","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{}"}},{"index":1,"id":"call_s2","type":"function","function":{"name":"fb","arguments":"{}"}}]}}]}`,
		`{"id":"c1","object":"chat.completion.chunk","created":1,"model":"gemini-3-pro","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
	}
	var events []ir.Event
	for _, f := range frames {
		evs, err := d.Feed("", f)
		if err != nil {
			t.Fatalf("Feed: %v", err)
		}
		events = append(events, evs...)
	}
	events = append(events, d.Finish()...)

	var agg ir.Aggregator
	for _, ev := range events {
		agg.Add(ev)
	}
	final := agg.Response()
	var uses []*ir.ToolUse
	for _, b := range final.Content {
		if b.ToolUse != nil {
			u := *b.ToolUse
			uses = append(uses, &u)
		}
	}
	if len(uses) != 2 {
		t.Fatalf("expected 2 tool uses, got %d (%+v)", len(uses), final.Content)
	}
	if uses[0].ID != "call_s1" || uses[0].Signature != sigB || uses[0].SignatureFrom != codec.ProtocolGemini {
		t.Fatalf("stream slot0 got id=%q sig=%q from=%q", uses[0].ID, uses[0].Signature, uses[0].SignatureFrom)
	}
	if uses[1].ID != "call_s2" || uses[1].Signature != "" {
		t.Fatalf("stream sibling call must not get fabricated signature: %+v", uses[1])
	}
}
