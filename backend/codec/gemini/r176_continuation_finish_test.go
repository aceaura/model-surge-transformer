package gemini

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/bridge"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

const r176TextBody = `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"hop one partial"}]},"finishReason":"CONTINUATION","continuationToken":"tok-123"}],"modelVersion":"gemini-4-argon","responseId":"resp-g1","usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":32768,"totalTokenCount":32778}}`

const r176ToolBody = `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"functionCall":{"name":"search_docs","args":{"query":"long report"}}}]},"finishReason":"CONTINUATION","continuationToken":"tok-xyz"}],"modelVersion":"gemini-4-argon","responseId":"resp-g2","usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":32768,"totalTokenCount":32778}}`

func TestR176ContinuationMapsToMaxTokensNonStreamAndNoToolPromotion(t *testing.T) {
	for _, tc := range []struct{ name, body string }{{"text", r176TextBody}, {"tool", r176ToolBody}} {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := DecodeResponse([]byte(tc.body))
			if err != nil {
				t.Fatalf("DecodeResponse: %v", err)
			}
			if resp.StopReason != ir.StopMaxTokens {
				t.Fatalf("StopReason = %q, want max_tokens (not end_turn/tool_use)", resp.StopReason)
			}
			for proto, want := range map[string]string{"anthropic": `"max_tokens"`, "chat_completions": `"length"`, "responses": `"incomplete"`, "gemini": `"MAX_TOKENS"`} {
				ic, ok := codec.Inbound(proto)
				if !ok {
					t.Fatalf("missing inbound %s", proto)
				}
				b, err := ic.EncodeResponse(resp)
				if err != nil {
					t.Fatalf("EncodeResponse %s: %v", proto, err)
				}
				if !strings.Contains(string(b), want) {
					t.Errorf("%s body missing %s: %s", proto, want, b)
				}
			}
		})
	}
}

func TestR176ContinuationStreamStopReasonAndTerminalState(t *testing.T) {
	for _, tc := range []struct{ name, part string }{
		{"text", `{"text":"partial"}`},
		{"tool", `{"functionCall":{"name":"search_docs","args":{"query":"x"}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := "data: {\"candidates\":[{\"index\":0,\"content\":{\"role\":\"model\",\"parts\":[" + tc.part + "]}}]}\n\n" +
				"data: {\"candidates\":[{\"index\":0,\"content\":{\"role\":\"model\",\"parts\":[]},\"finishReason\":\"CONTINUATION\",\"continuationToken\":\"tok\"}],\"usageMetadata\":{\"promptTokenCount\":10,\"candidatesTokenCount\":50,\"totalTokenCount\":60}}\n\n"
			gemOut, _ := codec.Outbound("gemini")
			gemIn, _ := codec.Inbound("gemini")
			br := bridge.New(gemOut.NewStreamDecoder(), gemIn.NewStreamEncoder(nil))
			var out strings.Builder
			sc := codec.NewFrameScanner(strings.NewReader(raw))
			for sc.Scan() {
				f := sc.Frame()
				frames, err := br.Feed(f.Event, f.Data)
				if err != nil {
					t.Fatalf("Feed: %v", err)
				}
				for _, fr := range frames {
					out.Write(fr)
					out.WriteString("\n\n")
				}
			}
			for _, fr := range br.Finish() {
				out.Write(fr)
				out.WriteString("\n\n")
			}
			if !strings.Contains(out.String(), `"finishReason":"MAX_TOKENS"`) {
				t.Errorf("bridged gemini stream missing MAX_TOKENS: %s", out.String())
			}
			// 直接确认 TerminalInfo
			sd := gemOut.NewStreamDecoder()
			sc2 := codec.NewFrameScanner(strings.NewReader(raw))
			for sc2.Scan() {
				f := sc2.Frame()
				if _, err := sd.Feed(f.Event, f.Data); err != nil {
					t.Fatalf("Feed2: %v", err)
				}
			}
			_ = sd.Finish()
			ti := sd.(codec.StreamTerminalInfo).TerminalInfo()
			if ti.StopReason != ir.StopMaxTokens || ti.State != ir.TerminalIncompleteBudget {
				t.Errorf("TerminalInfo = %+v, want stop=max_tokens state=incomplete_budget", ti)
			}
		})
	}
}
