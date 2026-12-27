package anthropic

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestStreamEncodeCitationAfterTextBlockClose(t *testing.T) {
	e := newStreamEncoder()
	var all []byte
	push := func(ev ir.Event) {
		frames, err := e.Encode(ev)
		if err != nil {
			t.Fatalf("Encode %+v: %v", ev.Type, err)
		}
		for _, f := range frames {
			all = append(all, f...)
			all = append(all, '\n')
		}
	}
	push(ir.Event{Type: ir.EvMessageStart, MessageID: "msg_1", Model: "m"})
	push(ir.Event{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockText}})
	push(ir.Event{Type: ir.EvTextDelta, Index: 0, Text: "Paris is the capital."})
	push(ir.Event{Type: ir.EvBlockStop, Index: 0})
	push(ir.Event{Type: ir.EvCitation, Index: 0, Citations: []ir.Citation{{URL: "https://example.com/doc", Title: "Doc", CitedText: "Paris"}}})

	s := string(all)
	if !strings.Contains(s, `"type":"citations_delta"`) || !strings.Contains(s, `"index":0`) || !strings.Contains(s, `"cited_text":"Paris"`) || !strings.Contains(s, `"encrypted_index"`) {
		t.Errorf("expected citations_delta on closed text block index 0, got:\n%s", s)
	}
	if notes := strings.Join(e.Notes(), "\n"); strings.Contains(notes, "citation") {
		t.Errorf("unexpected citation drop note: %s", notes)
	}

	// Negative: thinking block closed must not receive citations_delta.
	e2 := newStreamEncoder()
	for _, ev := range []ir.Event{
		{Type: ir.EvMessageStart, MessageID: "m1", Model: "m"},
		{Type: ir.EvBlockStart, Index: 1, Block: &ir.Block{Type: ir.BlockThinking}},
		{Type: ir.EvBlockStop, Index: 1},
	} {
		e2.Encode(ev)
	}
	f2, _ := e2.Encode(ir.Event{Type: ir.EvCitation, Index: 1, Citations: []ir.Citation{{URL: "https://example.com/doc", CitedText: "x"}}})
	if len(f2) != 0 {
		t.Errorf("thinking block must not emit citations_delta, got %q", f2)
	}
}

func TestGeminiThoughtSigFrameCitationsReachAnthropicStream(t *testing.T) {
	gemOc, ok := codec.Outbound("gemini")
	if !ok {
		t.Fatal("gemini outbound missing")
	}
	sd := gemOc.(interface{ NewStreamDecoder() codec.StreamDecoder }).NewStreamDecoder()
	antIc, _ := codec.Inbound("anthropic")
	enc := antIc.NewStreamEncoder(nil)

	raw := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris is the capital.","thoughtSignature":"sig1"}]},"finishReason":"STOP","groundingMetadata":{"groundingChunks":[{"retrievedContext":{"uri":"https://example.com/doc","title":"Doc","text":"Paris"}}]}}]}`
	evs, err := sd.Feed("", raw)
	if err != nil {
		t.Fatal(err)
	}
	var sb strings.Builder
	for _, ev := range evs {
		frames, err := enc.Encode(ev)
		if err != nil {
			t.Fatalf("Encode: %v", err)
		}
		for _, f := range frames {
			sb.Write(f)
			sb.WriteByte('\n')
		}
	}
	if !strings.Contains(sb.String(), `"citations_delta"`) {
		t.Errorf("Anthropic stream lost citations from Gemini thoughtSignature frame:\n%s", sb.String())
	}
}
