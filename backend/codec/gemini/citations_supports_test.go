package gemini

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestGroundingSupportsFillCitedTextAndFilterUnreferenced(t *testing.T) {
	raw := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris is the capital of France. It has many museums."}]},"finishReason":"STOP","groundingMetadata":{"groundingChunks":[{"web":{"uri":"https://example.com/paris","title":"Paris Wiki"}},{"web":{"uri":"https://example.com/unref","title":"Unreferenced"}}],"groundingSupports":[{"segment":{"startIndex":0,"endIndex":30,"text":"Paris is the capital of France"},"groundingChunkIndices":[0]}]}}]}`
	iresp, _, err := DecodeResponseLossy([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	var cits []ir.Citation
	for _, b := range iresp.Content {
		if b.Type == ir.BlockText {
			cits = append(cits, b.Citations...)
		}
	}
	if len(cits) != 1 {
		t.Fatalf("want 1 cited source (unref excluded), got %d: %+v", len(cits), cits)
	}
	c := cits[0]
	if c.URL != "https://example.com/paris" || c.CitedText != "Paris is the capital of France" || c.HasRange() {
		t.Errorf("bad citation fields: %+v", c)
	}

	antIc, _ := codec.Inbound("anthropic")
	ab, anotes, aerr := antIc.(codec.LossyResponseEncoder).EncodeResponseLossy(iresp)
	if aerr != nil {
		t.Fatal(aerr)
	}
	if !strings.Contains(string(ab), `"type":"web_search_result_location"`) || !strings.Contains(string(ab), `"cited_text":"Paris is the capital of France"`) {
		t.Errorf("anthropic response lacks web citation: %s", ab)
	}
	if strings.Contains(strings.Join(anotes, "\n"), "citation(s)") {
		t.Errorf("anthropic unexpected citation drop note: %v", anotes)
	}

	chatIc, _ := codec.Inbound("chat_completions")
	cb, _, cerr := chatIc.(codec.LossyResponseEncoder).EncodeResponseLossy(iresp)
	if cerr != nil {
		t.Fatal(cerr)
	}
	var cm struct {
		Choices []struct {
			Message struct {
				Annotations []struct {
					URLCitation struct {
						Start int    `json:"start_index"`
						End   int    `json:"end_index"`
						URL   string `json:"url"`
					} `json:"url_citation"`
				} `json:"annotations"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(cb, &cm); err != nil {
		t.Fatal(err)
	}
	if len(cm.Choices) != 1 || len(cm.Choices[0].Message.Annotations) != 1 {
		t.Fatalf("want 1 chat annotation, got %s", cb)
	}
	an := cm.Choices[0].Message.Annotations[0].URLCitation
	if an.Start != 0 || an.End != 30 || an.URL != "https://example.com/paris" {
		t.Errorf("bad chat annotation range/url: %+v", an)
	}
}

func TestGroundingSupportsCitedTextStreamingParity(t *testing.T) {
	d := newStreamDecoder()
	f1 := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris is the capital of France. It has many museums."}]}}]}`
	f2 := `{"candidates":[{"index":0,"finishReason":"STOP","groundingMetadata":{"groundingChunks":[{"web":{"uri":"https://example.com/paris","title":"Paris Wiki"}},{"web":{"uri":"https://example.com/unref","title":"Unreferenced"}}],"groundingSupports":[{"segment":{"text":"Paris is the capital of France"},"groundingChunkIndices":[0]}]}}]}`
	var cits []ir.Citation
	for _, f := range []string{f1, f2} {
		evs, err := d.Feed("", f)
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range evs {
			if ev.Type == ir.EvCitation {
				cits = append(cits, ev.Citations...)
			}
		}
	}
	if len(cits) != 1 || cits[0].CitedText != "Paris is the capital of France" {
		t.Errorf("stream citations mismatch: %+v", cits)
	}
}
