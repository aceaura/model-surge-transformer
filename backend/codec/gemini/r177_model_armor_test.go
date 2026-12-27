package gemini

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

const r177ArmorNoParts = `{"candidates":[{"index":0,"finishReason":"MODEL_ARMOR","finishMessage":"Violated filter: sexual_explicit"}],"modelVersion":"gemini-2.5-pro","responseId":"resp-g3"}`
const r177ArmorWithText = `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"unsafe response"}]},"finishReason":"MODEL_ARMOR","finishMessage":"Blocked by Model Armor: PII filter"}],"modelVersion":"gemini-2.5-pro","responseId":"resp-g1"}`

func TestR177ModelArmorFinishReasonAndNotes(t *testing.T) {
	if got := convertFinishReason("MODEL_ARMOR"); got != ir.StopContentFilter {
		t.Errorf("convertFinishReason(MODEL_ARMOR) = %q, want content_filter", got)
	}
	if finishReasonNeedsNonSafetyNote("MODEL_ARMOR") {
		t.Errorf("MODEL_ARMOR is a safety block, must not request non-safety note")
	}
	for _, body := range []string{r177ArmorNoParts, r177ArmorWithText} {
		resp, notes, err := DecodeResponseLossy([]byte(body))
		if err != nil {
			t.Fatalf("DecodeResponseLossy: %v", err)
		}
		if resp.StopReason != ir.StopContentFilter {
			t.Errorf("non-stream StopReason = %q, want content_filter", resp.StopReason)
		}
		joined := strings.Join(notes, "\n")
		if strings.Contains(joined, "not a content-safety block") {
			t.Errorf("contradictory non-safety note emitted for MODEL_ARMOR: %v", notes)
		}
		if !strings.Contains(joined, "Violated filter") && !strings.Contains(joined, "PII filter") {
			t.Errorf("expected finishMessage detail preserved in notes, got %v", notes)
		}
	}
}

func TestR177ModelArmorStreamAndCrossProtocolWire(t *testing.T) {
	resp, err := DecodeResponse([]byte(r177ArmorNoParts))
	if err != nil {
		t.Fatal(err)
	}
	for proto, want := range map[string]string{"anthropic": `"refusal"`, "chat_completions": `"content_filter"`, "responses": `"content_filter"`, "gemini": `"SAFETY"`} {
		ic, _ := codec.Inbound(proto)
		b, err := ic.EncodeResponse(resp)
		if err != nil {
			t.Fatalf("EncodeResponse %s: %v", proto, err)
		}
		if !strings.Contains(string(b), want) {
			t.Errorf("%s body missing %s: %s", proto, want, b)
		}
	}
	dec := newStreamDecoder()
	var stops []ir.StopReason
	for _, line := range strings.Split("data: "+r177ArmorNoParts, "\n") {
		evs, err := dec.Feed("", strings.TrimPrefix(line, "data: "))
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range evs {
			if ev.StopReason != "" {
				stops = append(stops, ev.StopReason)
			}
		}
	}
	for _, ev := range dec.Finish() {
		if ev.StopReason != "" {
			stops = append(stops, ev.StopReason)
		}
	}
	found := false
	for _, s := range stops {
		if s == ir.StopContentFilter {
			found = true
		}
	}
	if !found {
		t.Errorf("stream StopReason events = %v, want content_filter present", stops)
	}
}
