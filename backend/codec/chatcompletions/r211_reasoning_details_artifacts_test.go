package chatcompletions_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r211ThinkingSummary(blocks []ir.Block) (redactedData []string, texts []string, sigs []string) {
	for _, b := range blocks {
		if b.Type != ir.BlockThinking || b.Thinking == nil {
			continue
		}
		if b.Thinking.Redacted {
			redactedData = append(redactedData, b.Thinking.RedactedData)
			continue
		}
		texts = append(texts, b.Thinking.Text)
		sigs = append(sigs, b.Thinking.Signature)
	}
	return
}

func TestR211ChatNonStreamReasoningDetailsPreservesArtifactsToAnthropic(t *testing.T) {
	oc, _ := codec.Outbound(codec.ProtocolChatCompletions)
	lr := oc.(codec.LossyResponseDecoder)
	body := `{"id":"chatcmpl-rd","object":"chat.completion","created":1,"model":"claude-3-7-sonnet","choices":[{"index":0,"message":{"role":"assistant","content":"answer","reasoning_details":[{"type":"reasoning.encrypted","data":"REDACTED_ENCRYPTED_BLOB_123"},{"type":"reasoning.text","text":"visible plan","signature":"EqQBCgIYAhIM1gbcDa9GJwZA2b"}]},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":10,"total_tokens":15}}`
	resp, _, err := lr.DecodeResponseLossy([]byte(body))
	if err != nil {
		t.Fatalf("DecodeResponseLossy err: %v", err)
	}

	red, texts, sigs := r211ThinkingSummary(resp.Content)
	if len(red) != 1 || red[0] != "REDACTED_ENCRYPTED_BLOB_123" {
		t.Errorf("IR redacted blocks = %v, want [REDACTED_ENCRYPTED_BLOB_123]", red)
	}
	if strings.Join(texts, "|") != "visible plan" {
		t.Errorf("IR thinking texts = %v, want single [visible plan] (no dup/ciphertext)", texts)
	}
	foundSig := false
	for _, s := range sigs {
		if s == "EqQBCgIYAhIM1gbcDa9GJwZA2b" {
			foundSig = true
		}
	}
	if !foundSig {
		t.Errorf("IR thinking signatures = %v, missing preserved signature", sigs)
	}

	anthIn, ok := codec.Inbound("anthropic")
	if !ok {
		t.Fatal("anthropic inbound missing")
	}
	enc, err := anthIn.EncodeResponse(resp)
	if err != nil {
		t.Fatalf("anthropic EncodeResponse: %v", err)
	}
	var wire struct {
		Content []map[string]any `json:"content"`
	}
	if err := json.Unmarshal(enc, &wire); err != nil {
		t.Fatal(err)
	}
	sawRed, sawSignedThink, sawUnsignedPlainThink := false, false, false
	for _, cb := range wire.Content {
		switch cb["type"] {
		case "redacted_thinking":
			if cb["data"] == "REDACTED_ENCRYPTED_BLOB_123" {
				sawRed = true
			}
		case "thinking":
			if cb["thinking"] == "visible plan" {
				if cb["signature"] == "EqQBCgIYAhIM1gbcDa9GJwZA2b" {
					sawSignedThink = true
				} else if cb["signature"] == "" {
					sawUnsignedPlainThink = true
				}
			}
		}
	}
	if !sawRed {
		t.Errorf("anthropic response missing redacted_thinking data: %s", enc)
	}
	if !sawSignedThink || sawUnsignedPlainThink {
		t.Errorf("anthropic response thinking signature wrong (signed=%v unsigned=%v): %s", sawSignedThink, sawUnsignedPlainThink, enc)
	}
}

func TestR211ChatRequestHistoryReasoningDetailsPreservesArtifactsToAnthropic(t *testing.T) {
	ic, _ := codec.Inbound("chat_completions")
	reqBody := `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"},{"role":"assistant","reasoning_details":[{"type":"reasoning.encrypted","data":"ENC_BLOB_456"},{"type":"reasoning.text","text":"hist plan","signature":"EqQBCgIYAhIM1gbcDa9GJwZA2b"}],"content":"ans"},{"role":"user","content":"next"}]}`
	req, err := ic.DecodeRequest([]byte(reqBody))
	if err != nil {
		t.Fatalf("chat DecodeRequest: %v", err)
	}
	var asst *ir.Message
	for i := range req.Messages {
		if req.Messages[i].Role == ir.RoleAssistant {
			asst = &req.Messages[i]
			break
		}
	}
	if asst == nil {
		t.Fatal("assistant history message missing")
	}
	red, _, _ := r211ThinkingSummary(asst.Content)
	if len(red) != 1 || red[0] != "ENC_BLOB_456" {
		t.Errorf("request IR redacted = %v, want [ENC_BLOB_456]", red)
	}

	anthOut, _ := codec.Outbound("anthropic")
	enc, err := anthOut.EncodeRequest(req)
	if err != nil {
		t.Fatalf("anthropic EncodeRequest: %v", err)
	}
	var wreq struct {
		Messages []struct {
			Role    string           `json:"role"`
			Content []map[string]any `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(enc, &wreq); err != nil {
		t.Fatal(err)
	}
	sawRed, sawSig := false, false
	for _, m := range wreq.Messages {
		if m.Role != "assistant" {
			continue
		}
		for _, cb := range m.Content {
			if cb["type"] == "redacted_thinking" && cb["data"] == "ENC_BLOB_456" {
				sawRed = true
			}
			if cb["type"] == "thinking" && cb["thinking"] == "hist plan" && cb["signature"] == "EqQBCgIYAhIM1gbcDa9GJwZA2b" {
				sawSig = true
			}
		}
	}
	if !sawRed || !sawSig {
		t.Errorf("anthropic request missing redacted/signed thinking (red=%v sig=%v): %s", sawRed, sawSig, enc)
	}
}

func TestR211ReasoningDetailsControls(t *testing.T) {
	oc, _ := codec.Outbound(codec.ProtocolChatCompletions)
	lr := oc.(codec.LossyResponseDecoder)

	// 1. Foreign gAAAA ciphertext must never become an Anthropic redacted_thinking block.
	resp, _, err := lr.DecodeResponseLossy([]byte(`{"id":"c1","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"ok","reasoning_details":[{"type":"reasoning.encrypted","data":"gAAAAforeignpayload"}]}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if red, _, _ := r211ThinkingSummary(resp.Content); len(red) != 0 {
		t.Errorf("gAAAA ciphertext misclaimed as Anthropic redacted_thinking: %v", red)
	}

	// 2. Signature from unrelated text must not bind onto a different winning reasoning_content text.
	resp2, _, err := lr.DecodeResponseLossy([]byte(`{"id":"c2","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"ok","reasoning_content":"winner","reasoning_details":[{"type":"reasoning.text","text":"different text","signature":"EqSig111"}]}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	_, texts, sigs := r211ThinkingSummary(resp2.Content)
	if strings.Join(texts, "|") != "winner" {
		t.Errorf("priority text changed: %v", texts)
	}
	for _, s := range sigs {
		if s == "EqSig111" {
			t.Errorf("unrelated signature misbound to winner text: %v", sigs)
		}
	}
}
