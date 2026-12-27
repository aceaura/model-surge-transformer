package codec_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r248ucChatChunk(deltaJSON string) string {
	return `{"id":"chatcmpl-Wx9kLm2pQ7","object":"chat.completion.chunk","created":1767225600,"model":"gpt-4.1","choices":[{"index":0,"delta":` + deltaJSON + `}]}`
}

func r248ucBridgeChatSSE(t *testing.T, upstream []string, target string) (string, []ir.Event, []string) {
	t.Helper()
	up, ok := codec.Outbound("chat_completions")
	if !ok {
		t.Fatal("chat_completions outbound (stream decoder) missing")
	}
	dec := up.NewStreamDecoder()
	in, ok := codec.Inbound(target)
	if !ok {
		t.Fatalf("inbound %q missing", target)
	}
	enc := in.NewStreamEncoder(&ir.Request{Model: "gpt-4.1", Stream: true})

	var allEvents []ir.Event
	var out strings.Builder
	runEvents := func(evs []ir.Event) {
		allEvents = append(allEvents, evs...)
		for _, ev := range evs {
			frames, err := enc.Encode(ev)
			if err != nil {
				t.Fatalf("encode %s frame: %v", target, err)
			}
			for _, f := range frames {
				out.Write(f)
				if !strings.HasSuffix(string(f), "\n") {
					out.WriteByte('\n')
				}
			}
		}
	}
	for _, data := range upstream {
		evs, err := dec.Feed("", data)
		if err != nil {
			t.Fatalf("chat stream Feed: %v (%s)", err, data)
		}
		runEvents(evs)
	}
	runEvents(dec.Finish())
	for _, f := range enc.Finish() {
		out.Write(f)
		if !strings.HasSuffix(string(f), "\n") {
			out.WriteByte('\n')
		}
	}
	var notes []string
	if sn, ok := dec.(interface{ Notes() []string }); ok {
		notes = sn.Notes()
	}
	return out.String(), allEvents, notes
}

func r248ucSumCitations(evs []ir.Event) int {
	n := 0
	for _, ev := range evs {
		if ev.Type == ir.EvCitation {
			n += len(ev.Citations)
		}
	}
	return n
}

const r248ucAnnA = `{"type":"url_citation","url_citation":{"url":"https://example.com/paris","title":"Paris Guide","start_index":0,"end_index":5}}`
const r248ucAnnB = `{"type":"url_citation","url_citation":{"url":"https://example.org/seine","title":"Seine Info","start_index":6,"end_index":11}}`

func TestR248UCStreamEarlyCitationSurvivesAndReachesAnthropic(t *testing.T) {
	upstream := []string{
		r248ucChatChunk(`{"role":"assistant","annotations":[` + r248ucAnnA + `]}`),
		r248ucChatChunk(`{"content":"Paris is lovely."}`),
		`{"id":"chatcmpl-Wx9kLm2pQ7","object":"chat.completion.chunk","created":1767225600,"model":"gpt-4.1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		"[DONE]",
	}

	_, evs, notes := r248ucBridgeChatSSE(t, upstream, "chat_completions")
	if got := r248ucSumCitations(evs); got != 1 {
		t.Fatalf("IR citation count = %d, want 1 (early annotation before text); notes=%v", got, notes)
	}
	antSSE, antEvs, antNotes := r248ucBridgeChatSSE(t, upstream, "anthropic")
	if got := r248ucSumCitations(antEvs); got != 1 {
		t.Fatalf("anthropic bridge IR citation count = %d, want 1", got)
	}
	for _, n := range antNotes {
		if strings.Contains(n, "citation") && strings.Contains(n, "drop") {
			t.Errorf("unexpected citation drop note: %s", n)
		}
	}
	if !strings.Contains(antSSE, `"type":"citations_delta"`) || !strings.Contains(antSSE, `"url":"https://example.com/paris"`) || !strings.Contains(antSSE, `"cited_text":"Paris"`) {
		t.Fatalf("expected resolved citations_delta in Anthropic SSE, got:\n%s", antSSE)
	}
}

func TestR248UCStreamCumulativeCitationsDeduped(t *testing.T) {
	fin := `{"id":"chatcmpl-Wx9kLm2pQ7","object":"chat.completion.chunk","created":1767225600,"model":"gpt-4.1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`
	upstream := []string{
		r248ucChatChunk(`{"role":"assistant"}`),
		r248ucChatChunk(`{"content":"Paris is nice"}`), // text slot opens at index 0; replace below for offsets
	}
	// Use text where AnnB range [6:11] slices cleanly after prefix "Paris ".
	upstream[1] = r248ucChatChunk(`{"content":"Paris Seine"}`)
	upstream = append(upstream,
		r248ucChatChunk(`{"annotations":[`+r248ucAnnA+`]}`),
		r248ucChatChunk(`{"annotations":[`+r248ucAnnA+`,`+r248ucAnnB+`]}`),
		r248ucChatChunk(`{"annotations":[`+r248ucAnnB+`]}`),
		fin, "[DONE]")

	chatSSE, evs, notes := r248ucBridgeChatSSE(t, upstream, "chat_completions")
	if got := r248ucSumCitations(evs); got != 2 {
		t.Fatalf("IR citations after cumulative repeats = %d, want 2 (notes=%v)", got, notes)
	}
	// Outbound Chat stream must not carry duplicate url_citation entries either.
	if got := strings.Count(chatSSE, `"type":"url_citation"`); got != 2 {
		t.Fatalf("outbound chat SSE annotation count = %d, want 2:\n%s", got, chatSSE)
	}
}

func TestR248UCPositiveStreamInlineAnnotationsUnchanged(t *testing.T) {
	fin := `{"id":"chatcmpl-Wx9kLm2pQ7","object":"chat.completion.chunk","created":1767225600,"model":"gpt-4.1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`
	upstream := []string{
		r248ucChatChunk(`{"role":"assistant"}`),
		r248ucChatChunk(`{"content":"Paris Seine","annotations":[` + r248ucAnnA + `,` + r248ucAnnB + `]}`),
		fin, "[DONE]",
	}
	_, evs, notes := r248ucBridgeChatSSE(t, upstream, "chat_completions")
	if got := r248ucSumCitations(evs); got != 2 {
		t.Fatalf("inline IR citation count = %d, want 2", got)
	}
	for _, n := range notes {
		if strings.Contains(n, "no text block to attach") {
			t.Errorf("unexpected drop note: %s", n)
		}
	}
}

func TestR248UCPositiveStreamNeverTextAnnotationsStillNoted(t *testing.T) {
	fin := `{"id":"chatcmpl-Wx9kLm2pQ7","object":"chat.completion.chunk","created":1767225600,"model":"gpt-4.1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`
	upstream := []string{
		r248ucChatChunk(`{"role":"assistant","annotations":[` + r248ucAnnA + `]}`),
		fin, "[DONE]",
	}
	antSSE, _, notes := r248ucBridgeChatSSE(t, upstream, "anthropic")
	found := false
	for _, n := range notes {
		if strings.Contains(n, "no text block to attach") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected DroppedCitationsNote for never-attached annotations, got %v", notes)
	}
	if strings.Contains(antSSE, "citations_delta") {
		t.Fatalf("no-text stream must not emit citations_delta:\n%s", antSSE)
	}
}
