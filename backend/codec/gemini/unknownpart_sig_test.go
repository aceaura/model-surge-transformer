package gemini

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestUnknownPartWithThoughtSignatureStillNoted(t *testing.T) {
	parts := map[string]string{
		"executableCode":      `{"language":"PYTHON","code":"print(1)"}`,
		"codeExecutionResult": `{"outcome":"OUTCOME_OK"}`,
		"toolCall":            `{"id":"tc1","toolType":"TOOL_TYPE_SEARCH"}`,
		"toolResponse":        `{"id":"tc1"}`,
	}
	for kind, payload := range parts {
		raw := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{` +
			`"` + kind + `":` + payload + `,"thoughtSignature":"AQIDBA=="` +
			`}]},"finishReason":"STOP"}]}`

		iresp, notes, err := DecodeResponseLossy([]byte(raw))
		if err != nil {
			t.Fatalf("%s DecodeResponseLossy: %v", kind, err)
		}
		joined := strings.Join(notes, "\n")
		if !strings.Contains(joined, "unmodeled") || !strings.Contains(joined, kind) {
			t.Errorf("%s non-stream notes missing unmodeled kind: %v", kind, notes)
		}
		hasSig := false
		for _, b := range iresp.Content {
			if b.Type == ir.BlockThinking && b.Thinking != nil && b.Thinking.Signature != "" {
				hasSig = true
			}
		}
		if !hasSig {
			t.Errorf("%s non-stream lost thinking signature block", kind)
		}

		d := newStreamDecoder()
		sawSigDelta := false
		evs, err := d.Feed("", raw)
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range evs {
			if ev.Type == ir.EvSigDelta && ev.Text != "" {
				sawSigDelta = true
			}
		}
		fin := d.Finish()
		for _, ev := range fin {
			if ev.Type == ir.EvSigDelta && ev.Text != "" {
				sawSigDelta = true
			}
		}
		if !sawSigDelta {
			t.Errorf("%s stream lost EvSigDelta", kind)
		}
		snotes := strings.Join(d.Notes(), "\n")
		if !strings.Contains(snotes, "unmodeled") || !strings.Contains(snotes, kind) {
			t.Errorf("%s stream notes missing unmodeled kind: %s", kind, snotes)
		}
	}
}

func TestPureThoughtSignatureNoUnknownNote(t *testing.T) {
	raw := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"thoughtSignature":"AQIDBA=="}]},"finishReason":"STOP"}]}`
	_, notes, err := DecodeResponseLossy([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(notes, "\n"), "unmodeled") {
		t.Errorf("pure signature should not report unmodeled: %v", notes)
	}
	d := newStreamDecoder()
	d.Feed("", raw)
	d.Finish()
	if strings.Contains(strings.Join(d.Notes(), "\n"), "unmodeled") {
		t.Errorf("pure signature stream should not report unmodeled: %v", d.Notes())
	}
}
