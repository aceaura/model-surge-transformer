package codec_test

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

const (
	r264wcSig1 = "EqQBCgIYAhIM1gbcDa9GJwZA2b"
	r264wcSig2 = "EioBCgIYAhIM2gbcDa9GJwZA2c"
)

func r264wcThinkingBlocks(blocks []ir.Block) []ir.Block {
	var out []ir.Block
	for _, b := range blocks {
		if b.Type == ir.BlockThinking && b.Thinking != nil && !b.Thinking.Redacted {
			out = append(out, b)
		}
	}
	return out
}

func TestR264WCMultiSignedReasoningDetailsPreservesSignatures(t *testing.T) {
	oc, _ := codec.Outbound(codec.ProtocolChatCompletions)
	lr := oc.(codec.LossyResponseDecoder)
	body := `{"id":"chatcmpl-r264wc","object":"chat.completion","created":1700000000,"model":"claude-sonnet-4-5","choices":[{"index":0,"message":{"role":"assistant","content":"Final answer","reasoning_details":[{"type":"reasoning.text","text":"First thought. ","signature":"` + r264wcSig1 + `"},{"type":"reasoning.text","text":"Second thought.","signature":"` + r264wcSig2 + `"}]},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":10,"total_tokens":15}}`
	resp, notes, err := lr.DecodeResponseLossy([]byte(body))
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	tbs := r264wcThinkingBlocks(resp.Content)
	if len(tbs) != 2 || tbs[0].Thinking.Text != "First thought. " || tbs[0].Thinking.Signature != r264wcSig1 ||
		tbs[1].Thinking.Text != "Second thought." || tbs[1].Thinking.Signature != r264wcSig2 {
		t.Errorf("IR thinking blocks lost per-block signatures (notes=%v): %+v", notes, tbs)
	}
	for i, b := range tbs {
		if b.Thinking.SignatureFrom != codec.ProtocolAnthropic {
			t.Errorf("thinking block %d SignatureFrom = %q, want anthropic", i, b.Thinking.SignatureFrom)
		}
	}

	// Non-stream response to Anthropic client.
	anthIn, _ := codec.Inbound(codec.ProtocolAnthropic)
	wireResp, err := anthIn.EncodeResponse(resp)
	if err != nil {
		t.Fatalf("anthropic EncodeResponse: %v", err)
	}
	r264wcAssertWireThinkingSigs(t, wireResp, []string{r264wcSig1, r264wcSig2})

	// Assistant history replay to Anthropic upstream.
	ic, _ := codec.Inbound(codec.ProtocolChatCompletions)
	reqBody := `{"model":"m","messages":[{"role":"user","content":"hi"},{"role":"assistant","reasoning_details":[{"type":"reasoning.text","text":"First thought. ","signature":"` + r264wcSig1 + `"},{"type":"reasoning.text","text":"Second thought.","signature":"` + r264wcSig2 + `"}],"content":"Final answer"},{"role":"user","content":"next"}]}`
	req, err := ic.DecodeRequest([]byte(reqBody))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	var foundHist bool
	for _, m := range req.Messages {
		if m.Role == ir.RoleAssistant {
			ht := r264wcThinkingBlocks(m.Content)
			if len(ht) == 2 && ht[0].Thinking.Signature == r264wcSig1 && ht[1].Thinking.Signature == r264wcSig2 {
				foundHist = true
			}
		}
	}
	if !foundHist {
		t.Errorf("request history multi-signature reasoning_details lost signatures")
	}
}

func r264wcAssertWireThinkingSigs(t *testing.T, wire []byte, wantSigs []string) {
	t.Helper()
	var w struct {
		Content []map[string]any `json:"content"`
	}
	if err := json.Unmarshal(wire, &w); err != nil {
		t.Fatalf("unmarshal wire response: %v", err)
	}
	var sigs, texts []string
	for _, cb := range w.Content {
		if cb["type"] == "thinking" {
			s, _ := cb["signature"].(string)
			tx, _ := cb["thinking"].(string)
			sigs = append(sigs, s)
			texts = append(texts, tx)
		}
	}
	if len(sigs) != len(wantSigs) {
		t.Fatalf("wire thinking count = %d (%v), want %d sigs %v", len(sigs), sigs, len(wantSigs), wantSigs)
	}
	for i := range wantSigs {
		if sigs[i] != wantSigs[i] {
			t.Errorf("wire thinking[%d] signature = %q, want %q (texts=%v)", i, sigs[i], wantSigs[i], texts)
		}
	}
}

func TestR264WCMultiSignedReasoningDetailsPositiveControls(t *testing.T) {
	oc, _ := codec.Outbound(codec.ProtocolChatCompletions)
	lr := oc.(codec.LossyResponseDecoder)

	// Control 1: single signed reasoning.text + encrypted entry still works.
	single := `{"id":"c-single","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"ans","reasoning_details":[{"type":"reasoning.encrypted","data":"REDACTED_PAYLOAD_1"},{"type":"reasoning.text","text":"only plan","signature":"` + r264wcSig1 + `"}]}}]}`
	resp, _, err := lr.DecodeResponseLossy([]byte(single))
	if err != nil {
		t.Fatalf("DecodeResponseLossy single: %v", err)
	}
	var redCount int
	for _, b := range resp.Content {
		if b.Type == ir.BlockThinking && b.Thinking != nil && b.Thinking.Redacted && b.Thinking.RedactedData == "REDACTED_PAYLOAD_1" {
			redCount++
		}
	}
	if redCount != 1 {
		t.Fatalf("redacted block count = %d, want 1", redCount)
	}
	anthIn, _ := codec.Inbound(codec.ProtocolAnthropic)
	wireResp, err := anthIn.EncodeResponse(resp)
	if err != nil {
		t.Fatal(err)
	}
	r264wcAssertWireThinkingSigs(t, wireResp, []string{r264wcSig1})

	// Control 2: higher-priority reasoning_content wins over multi-signed reasoning_details.
	override := `{"id":"c-ovr","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"ans","reasoning_content":"override plan","reasoning_details":[{"type":"reasoning.text","text":"First thought. ","signature":"` + r264wcSig1 + `"},{"type":"reasoning.text","text":"Second thought.","signature":"` + r264wcSig2 + `"}]}}]}`
	resp, _, err = lr.DecodeResponseLossy([]byte(override))
	if err != nil {
		t.Fatal(err)
	}
	tbs := r264wcThinkingBlocks(resp.Content)
	if len(tbs) != 1 || tbs[0].Thinking.Text != "override plan" {
		t.Fatalf("reasoning_content priority broken: %+v", tbs)
	}

	// Control 3: unsigned multi-item reasoning_details text merge unchanged.
	unsigned := `{"id":"c-uns","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"ans","reasoning_details":[{"type":"reasoning.text","text":"rd1 "},{"type":"reasoning.text","text":"rd2"}]}}]}`
	resp, _, err = lr.DecodeResponseLossy([]byte(unsigned))
	if err != nil {
		t.Fatal(err)
	}
	tbs = r264wcThinkingBlocks(resp.Content)
	if len(tbs) != 1 || tbs[0].Thinking.Text != "rd1 rd2" {
		t.Fatalf("unsigned merge changed: %+v", tbs)
	}
	_ = chatcompletions.Name
}
