package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r282zaDecodeChatReq(t *testing.T, body string) *ir.Request {
	t.Helper()
	in, ok := codec.Inbound(codec.ProtocolChatCompletions)
	if !ok {
		t.Fatal("no chat_completions inbound")
	}
	req, err := in.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("decode chat request: %v", err)
	}
	return req
}

func r282zaEncodeReq(t *testing.T, dst string, req *ir.Request) (map[string]any, error) {
	t.Helper()
	out, ok := codec.Outbound(dst)
	if !ok {
		t.Fatalf("no outbound %s", dst)
	}
	b, err := out.EncodeRequest(req)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return m, nil
}

func r282zaContentParts(t *testing.T, msg map[string]any) []map[string]any {
	t.Helper()
	raw, ok := msg["content"].([]any)
	if !ok {
		t.Fatalf("content is not array: %#v", msg["content"])
	}
	parts := make([]map[string]any, 0, len(raw))
	for _, v := range raw {
		m, ok := v.(map[string]any)
		if !ok {
			t.Fatalf("part is not object: %#v", v)
		}
		parts = append(parts, m)
	}
	return parts
}

func TestR282ZARefusalPartRequestCrossFamily(t *testing.T) {
	req := r282zaDecodeChatReq(t, `{"model":"gpt-4o","messages":[
		{"role":"user","content":"How do I pick a lock?"},
		{"role":"assistant","content":[{"type":"refusal","refusal":"I cannot assist with that."}]},
		{"role":"user","content":"Why not?"}
	]}`)
	var found bool
	for _, m := range req.Messages {
		if m.Role != ir.RoleAssistant {
			continue
		}
		found = true
		var refusals, opaques int
		for _, b := range m.Content {
			if b.Type == ir.BlockRefusal && b.Text == "I cannot assist with that." {
				refusals++
			}
			if b.Type == ir.BlockOpaque {
				opaques++
			}
		}
		if refusals != 1 || opaques != 0 {
			t.Errorf("assistant IR blocks got refusals=%d opaques=%d, want refusals=1 opaques=0 (%+v)", refusals, opaques, m.Content)
		}
	}
	if !found {
		t.Fatal("assistant message lost")
	}

	rm, err := r282zaEncodeReq(t, codec.ProtocolResponses, req)
	if err != nil {
		t.Errorf("encode to Responses request failed: %v", err)
	} else {
		rawIn, _ := rm["input"].([]any)
		var sawRefusal bool
		for _, it := range rawIn {
			item, ok := it.(map[string]any)
			if !ok || item["role"] != "assistant" || item["content"] == nil {
				continue
			}
			if s, ok := item["content"].(string); ok {
				if strings.Contains(s, "I cannot assist with that.") {
					t.Errorf("refusal text leaked into string input: %q", s)
				}
				continue
			}
			for _, p := range r282zaContentParts(t, item) {
				switch p["type"] {
				case "refusal":
					if p["refusal"] == "I cannot assist with that." {
						sawRefusal = true
					}
				default:
					if txt, ok := p["text"].(string); ok && strings.Contains(txt, "I cannot assist with that.") {
						t.Errorf("refusal text merged into text part: %#v", p)
					}
				}
			}
		}
		if !sawRefusal {
			t.Errorf("Responses input has no refusal part with exact text: %#v", rm["input"])
		}
	}

	am, err := r282zaEncodeReq(t, codec.ProtocolAnthropic, req)
	if err != nil {
		t.Errorf("encode to Anthropic request failed: %v", err)
	} else {
		if !strings.Contains(mustJSON(t, am["messages"]), "I cannot assist with that.") {
			t.Errorf("Anthropic messages lost refusal text: %#v", am["messages"])
		}
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestR282ZARefusalPartResponseToResponses(t *testing.T) {
	oc, ok := codec.Outbound(codec.ProtocolChatCompletions)
	if !ok {
		t.Fatal("no chat outbound")
	}
	rd := oc.(codec.LossyResponseDecoder)
	resp, _, err := rd.DecodeResponseLossy([]byte(`{
		"id":"chatcmpl-Wx9kLm2pQ7","object":"chat.completion","created":1730000000,"model":"gpt-4o",
		"choices":[{"index":0,"message":{"role":"assistant","content":[{"type":"refusal","refusal":"I cannot provide that."}],"refusal":null},"finish_reason":"stop"}]
	}`))
	if err != nil {
		t.Fatalf("decode chat response: %v", err)
	}
	if len(resp.Content) == 0 {
		t.Fatal("empty response content")
	}
	var refusals, opaques int
	for _, b := range resp.Content {
		if b.Type == ir.BlockRefusal && b.Text == "I cannot provide that." {
			refusals++
		}
		if b.Type == ir.BlockOpaque {
			opaques++
		}
	}
	if refusals != 1 || opaques != 0 {
		t.Errorf("IR response blocks got refusals=%d opaques=%d (%+v)", refusals, opaques, resp.Content)
	}

	inR, _ := codec.Inbound(codec.ProtocolResponses)
	re := inR.(codec.LossyResponseEncoder)
	rb, _, err := re.EncodeResponseLossy(resp)
	if err != nil {
		t.Errorf("encode Responses response: %v", err)
	} else {
		var rmap map[string]any
		_ = json.Unmarshal(rb, &rmap)
		if ot, ok := rmap["output_text"].(string); ok && strings.Contains(ot, "I cannot provide that.") {
			t.Errorf("refusal duplicated into output_text: %q", ot)
		}
		s := string(rb)
		if !strings.Contains(s, `"type":"refusal"`) || !strings.Contains(s, `"refusal":"I cannot provide that."`) {
			t.Errorf("Responses response missing refusal output part: %s", s)
		}
	}

	inA, _ := codec.Inbound(codec.ProtocolAnthropic)
	ae := inA.(codec.LossyResponseEncoder)
	ab, _, err := ae.EncodeResponseLossy(resp)
	if err != nil {
		t.Errorf("encode Anthropic response: %v", err)
	} else {
		var amap map[string]any
		_ = json.Unmarshal(ab, &amap)
		content, _ := amap["content"].([]any)
		var gotText string
		for _, c := range content {
			cm := c.(map[string]any)
			if cm["type"] == "text" {
				gotText += cm["text"].(string)
			}
		}
		if gotText != "I cannot provide that." {
			t.Errorf("Anthropic response text blocks got %q, want exact refusal text", gotText)
		}
	}
}

func TestR282ZARefusalPartMixedWithTextNotMerged(t *testing.T) {
	req := r282zaDecodeChatReq(t, `{"model":"gpt-4o","messages":[
		{"role":"assistant","content":[{"type":"text","text":"Here is part."},{"type":"refusal","refusal":"But cannot finish."}]}
	]}`)
	var blocks []ir.Block
	for _, m := range req.Messages {
		if m.Role == ir.RoleAssistant {
			blocks = append(blocks, m.Content...)
		}
	}
	var texts, refusals, opaques int
	for _, b := range blocks {
		switch b.Type {
		case ir.BlockText:
			texts++
		case ir.BlockRefusal:
			refusals++
		case ir.BlockOpaque:
			opaques++
		}
	}
	if texts != 1 || refusals != 1 || opaques != 0 {
		t.Errorf("IR mixed blocks texts=%d refusals=%d opaques=%d (%+v)", texts, refusals, opaques, blocks)
	}

	rm, err := r282zaEncodeReq(t, codec.ProtocolResponses, req)
	if err != nil {
		t.Errorf("encode mixed to Responses: %v", err)
		return
	}
	var sawText, sawRefusal bool
	for _, it := range rm["input"].([]any) {
		item := it.(map[string]any)
		if item["role"] != "assistant" || item["content"] == nil {
			continue
		}
		for _, p := range r282zaContentParts(t, item) {
			if p["type"] == "refusal" && p["refusal"] == "But cannot finish." {
				sawRefusal = true
			}
			if (p["type"] == "output_text" || p["type"] == "input_text") && p["text"] == "Here is part." {
				sawText = true
			}
			if txt, ok := p["text"].(string); ok && strings.Contains(txt, "But cannot finish.") {
				t.Errorf("refusal text merged into text part: %#v", p)
			}
		}
	}
	if !sawText || !sawRefusal {
		t.Errorf("Responses parts sawText=%v sawRefusal=%v", sawText, sawRefusal)
	}
}

func TestR282ZAPositiveTopLevelRefusalField(t *testing.T) {
	req := r282zaDecodeChatReq(t, `{"model":"gpt-4o","messages":[{"role":"assistant","content":null,"refusal":"No thanks."}]}`)
	var refusals, opaques int
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.Type == ir.BlockRefusal && b.Text == "No thanks." {
				refusals++
			}
			if b.Type == ir.BlockOpaque {
				opaques++
			}
		}
	}
	if refusals != 1 || opaques != 0 {
		t.Fatalf("top-level refusal field IR changed: refusals=%d opaques=%d", refusals, opaques)
	}
	rm, err := r282zaEncodeReq(t, codec.ProtocolResponses, req)
	if err != nil || !strings.Contains(mustJSON(t, rm), `"refusal":"No thanks."`) {
		t.Fatalf("Responses refusal part missing (err=%v): %s", err, mustJSON(t, rm))
	}
}

func TestR282ZAPositiveUnknownPartOpaqueRoundtrip(t *testing.T) {
	req := r282zaDecodeChatReq(t, `{"model":"gpt-4o","messages":[{"role":"assistant","content":[{"type":"vendor_custom","payload":{"k":1}}]}]}`)
	var opaques int
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.Type == ir.BlockOpaque {
				opaques++
			}
		}
	}
	if opaques != 1 {
		t.Fatalf("unknown part not BlockOpaque: %+v", req.Messages[0].Content)
	}
	cm, err := r282zaEncodeReq(t, codec.ProtocolChatCompletions, req)
	if err != nil || !strings.Contains(mustJSON(t, cm), `"vendor_custom"`) {
		t.Fatalf("Chat same-family opaque roundtrip broken (err=%v)", err)
	}
	if _, err := r282zaEncodeReq(t, codec.ProtocolResponses, req); err == nil {
		t.Fatalf("cross-family BlockOpaque into Responses must return error")
	}
}
