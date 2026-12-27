package gemini_test

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR219GeminiProtoJSONSnakeCaseResponseAliases(t *testing.T) {
	snake := []byte(`{
      "candidates":[{"content":{"role":"model","parts":[{"text":"snake"}]},"finish_reason":"STOP","finish_message":"done detail","index":0,"safety_ratings":[{"category":"HARM_CATEGORY_HATE_SPEECH","probability":"LOW"}]}],
      "usage_metadata":{"prompt_token_count":4,"candidates_token_count":2,"total_token_count":6},
      "model_version":"gemini-2.5-pro","response_id":"resp_snake"
    }`)
	camel := []byte(`{
      "candidates":[{"content":{"role":"model","parts":[{"text":"snake"}]},"finishReason":"STOP","finishMessage":"done detail","index":0,"safetyRatings":[{"category":"HARM_CATEGORY_HATE_SPEECH","probability":"LOW"}]}],
      "usageMetadata":{"promptTokenCount":4,"candidatesTokenCount":2,"totalTokenCount":6},
      "modelVersion":"gemini-2.5-pro","responseId":"resp_snake"
    }`)
	oc, ok := codec.Outbound("gemini")
	if !ok {
		t.Fatal("gemini outbound missing")
	}
	dec := oc.(codec.LossyResponseDecoder)
	got, gotNotes, err := dec.DecodeResponseLossy(snake)
	if err != nil {
		t.Fatalf("snake decode err: %v", err)
	}
	want, wantNotes, err := dec.DecodeResponseLossy(camel)
	if err != nil {
		t.Fatalf("camel decode err: %v", err)
	}
	if got.ID != "resp_snake" {
		t.Errorf("ID = %q, want resp_snake", got.ID)
	}
	if got.Model != "gemini-2.5-pro" {
		t.Errorf("Model = %q, want gemini-2.5-pro", got.Model)
	}
	if got.StopReason != ir.StopEndTurn {
		t.Errorf("StopReason = %q, want %q (finish_reason STOP)", got.StopReason, ir.StopEndTurn)
	}
	if !reflect.DeepEqual(gotNotes, wantNotes) {
		t.Errorf("notes differ between snake_case and camelCase:\n snake=%v\n camel=%v", gotNotes, wantNotes)
	}
	if !reflect.DeepEqual(got.Usage, want.Usage) {
		t.Errorf("usage mismatch: got %+v want %+v", got.Usage, want.Usage)
	}
	ic, _ := codec.Inbound("gemini")
	out, _, err := ic.(codec.LossyResponseEncoder).EncodeResponseLossy(got)
	if err != nil {
		t.Fatalf("gemini re-encode: %v", err)
	}
	for _, key := range [][]byte{[]byte(`"finishReason":"STOP"`), []byte(`"modelVersion":"gemini-2.5-pro"`), []byte(`"responseId":"resp_snake"`), []byte(`"promptTokenCount":4`)} {
		if !bytes.Contains(out, key) {
			t.Errorf("re-encoded Gemini body missing %s: %s", key, out)
		}
	}

	// Prompt feedback snake_case parity (block_reason + prompt safety_ratings, no candidates).
	snakePF := []byte(`{"prompt_feedback":{"block_reason":"PROHIBITED_CONTENT","safety_ratings":[{"category":"HARM_CATEGORY_SEXUALLY_EXPLICIT","probability":"HIGH"}]}}`)
	camelPF := []byte(`{"promptFeedback":{"blockReason":"PROHIBITED_CONTENT","safetyRatings":[{"category":"HARM_CATEGORY_SEXUALLY_EXPLICIT","probability":"HIGH"}]}}`)
	g1, n1, err := dec.DecodeResponseLossy(snakePF)
	if err != nil {
		t.Fatalf("snake prompt_feedback err: %v", err)
	}
	g2, n2, err := dec.DecodeResponseLossy(camelPF)
	if err != nil {
		t.Fatalf("camel prompt_feedback err: %v", err)
	}
	if g1.StopReason != g2.StopReason || !reflect.DeepEqual(n1, n2) {
		t.Errorf("prompt_feedback parity failed: snake stop=%q notes=%v, camel stop=%q notes=%v", g1.StopReason, n1, g2.StopReason, n2)
	}
	if len(n1) == 0 {
		t.Errorf("expected prompt safety ratings / block detail notes to be surfaced, got none")
	}

	// protojson precedence: non-null camelCase wins over snake_case; null camelCase falls back.
	prec := []byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"x"}]},"finishReason":"MAX_TOKENS","finish_reason":"STOP"}]}`)
	gp, _, err := dec.DecodeResponseLossy(prec)
	if err != nil {
		t.Fatalf("precedence decode: %v", err)
	}
	if gp.StopReason != ir.StopMaxTokens {
		t.Errorf("camelCase non-null must win: got StopReason %q want %q", gp.StopReason, ir.StopMaxTokens)
	}
	precNull := []byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"x"}]},"finishReason":null,"finish_reason":"STOP"}]}`)
	gpn, _, err := dec.DecodeResponseLossy(precNull)
	if err != nil {
		t.Fatalf("null precedence decode: %v", err)
	}
	if gpn.StopReason != ir.StopEndTurn {
		t.Errorf("null camelCase must fall back to snake_case: got StopReason %q want %q", gpn.StopReason, ir.StopEndTurn)
	}
	_ = json.Valid
}
