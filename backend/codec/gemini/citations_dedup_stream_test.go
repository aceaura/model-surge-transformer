package gemini

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestGroundingCitationsCrossFrameDedupedStreaming(t *testing.T) {
	d := newStreamDecoder()
	frames := []string{
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"Paris is nice."}]}}]}`,
		`{"candidates":[{"content":{"role":"model","parts":[{"text":" It is sunny."}]},"groundingMetadata":{"groundingChunks":[{"web":{"uri":"https://example.com/paris","title":"Paris"}}]}}]}`,
		`{"candidates":[{"content":{"role":"model","parts":[{"text":" More."}]},"groundingMetadata":{"groundingChunks":[{"web":{"uri":"https://example.com/paris","title":"Paris"}},{"web":{"uri":"https://example.com/wiki","title":"Wiki"}}]}}]}`,
		`{"candidates":[{"finishReason":"STOP","groundingMetadata":{"groundingChunks":[{"web":{"uri":"https://example.com/paris","title":"Paris"}},{"web":{"uri":"https://example.com/wiki","title":"Wiki"}}]}}]}`,
	}
	var evs []ir.Event
	var urls []string
	for _, f := range frames {
		out, err := d.Feed("", f)
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range out {
			evs = append(evs, ev)
			if ev.Type == ir.EvCitation {
				for _, c := range ev.Citations {
					urls = append(urls, c.URL)
				}
			}
		}
	}
	if len(urls) != 2 {
		t.Fatalf("want 2 distinct citation URLs across frames, got %d: %v", len(urls), urls)
	}
	if urls[0] != "https://example.com/paris" || urls[1] != "https://example.com/wiki" {
		t.Errorf("unexpected URL order/set: %v", urls)
	}

	chatIc, _ := codec.Inbound("chat_completions")
	enc := chatIc.NewStreamEncoder(&ir.Request{Model: "m", Stream: true})
	sse := ""
	for _, ev := range evs {
		ef, err := enc.Encode(ev)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range ef {
			sse += string(f) + "\n"
		}
	}
	if n := strings.Count(sse, `"type":"url_citation"`); n != 2 {
		t.Errorf("Chat stream should emit 2 url_citation annotations, got %d:\n%s", n, sse)
	}
}
