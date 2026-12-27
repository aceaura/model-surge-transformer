package chatcompletions

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestChatStreamEventErrorFlatBodyClassifiedAsRateLimit(t *testing.T) {
	d := newStreamDecoder()
	evs, err := d.Feed("error", `{"message":"Rate limit reached, please try again in 20s","code":"rate_limit_exceeded","type":"rate_limit_error"}`)
	if err != nil {
		t.Fatalf("Feed err: %v", err)
	}
	if len(evs) != 1 || evs[0].Type != ir.EvError || evs[0].Err == nil {
		t.Fatalf("expected 1 immediate EvError, got %+v", evs)
	}
	ie := evs[0].Err
	if ie.Kind != ir.ErrRateLimit {
		t.Errorf("kind = %q, want rate_limit (msg=%s)", ie.Kind, ie.Message)
	}
	if !strings.Contains(ie.Message, "Rate limit reached") {
		t.Errorf("message %q lost upstream text", ie.Message)
	}
	if strings.Contains(ie.Message, "prematurely") || strings.Contains(ie.Message, "stream_premature_eof") {
		t.Errorf("reported premature eof instead of rate limit: %s", ie.Message)
	}

	if more, err := d.Feed("", "[DONE]"); err != nil || len(more) != 0 {
		t.Errorf("[DONE] after error emitted %v (err=%v)", more, err)
	}
	if fin := d.Finish(); len(fin) != 0 {
		t.Errorf("Finish after error emitted extra events: %+v", fin)
	}

	// Cross-protocol render to Anthropic client: rate_limit_error type preserved.
	icA, ok := codec.Inbound("anthropic")
	if !ok {
		t.Fatal("anthropic inbound missing")
	}
	enc := icA.NewStreamEncoder(nil)
	var sb strings.Builder
	for _, ev := range evs {
		frames, err := enc.Encode(ev)
		if err != nil {
			t.Fatalf("anthropic Encode: %v", err)
		}
		for _, f := range frames {
			sb.Write(f)
			sb.WriteByte('\n')
		}
	}
	out := sb.String()
	if !strings.Contains(out, `"type":"rate_limit_error"`) || !strings.Contains(out, "Rate limit reached") {
		t.Errorf("anthropic stream error output mismatch:\n%s", out)
	}
}

func TestChatStreamStringErrorFieldEmitsErrorNotPrematureEOF(t *testing.T) {
	for _, eventName := range []string{"error", ""} {
		d := newStreamDecoder()
		evs, err := d.Feed(eventName, `{"error":"Model is overloaded, try again later"}`)
		if err != nil {
			t.Fatalf("Feed(%q) err: %v", eventName, err)
		}
		if len(evs) != 1 || evs[0].Type != ir.EvError || evs[0].Err == nil {
			t.Fatalf("Feed(%q): expected 1 immediate EvError, got %+v", eventName, evs)
		}
		ie := evs[0].Err
		if !strings.Contains(ie.Message, "Model is overloaded, try again later") {
			t.Errorf("Feed(%q): message %q lost original error text", eventName, ie.Message)
		}
		if strings.Contains(ie.Message, "prematurely") || strings.Contains(ie.Message, "stream_premature_eof") {
			t.Errorf("Feed(%q): got premature eof: %s", eventName, ie.Message)
		}
		_, _ = d.Feed("", "[DONE]")
		if fin := d.Finish(); len(fin) != 0 {
			t.Errorf("Feed(%q): Finish emitted late events %+v", eventName, fin)
		}
	}
}

func TestChatStreamNormalChunkWithoutErrorUnchanged(t *testing.T) {
	// Normal chunk whose content text mentions rate_limit_exceeded / error.
	d := newStreamDecoder()
	evs, err := d.Feed("", `{"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"content":"error: rate_limit_exceeded"}}]}`)
	if err != nil {
		t.Fatalf("Feed normal err: %v", err)
	}
	sawText := false
	for _, ev := range evs {
		if ev.Type == ir.EvError {
			t.Errorf("normal content chunk produced EvError: %+v", ev.Err)
		}
		if ev.Type == ir.EvTextDelta && strings.Contains(ev.Text, "rate_limit_exceeded") {
			sawText = true
		}
	}
	if !sawText {
		t.Errorf("normal chunk content not delivered: %+v", evs)
	}

	// Even if an upstream labels a chunk carrying real choices as event: error,
	// do not swallow a real non-empty choices payload into a fabricated error.
	d2 := newStreamDecoder()
	evs2, err := d2.Feed("error", `{"id":"c2","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"content":"hi"}}]}`)
	if err != nil {
		t.Fatalf("Feed error+choices err: %v", err)
	}
	for _, ev := range evs2 {
		if ev.Type == ir.EvError {
			t.Errorf("chunk with non-empty choices treated as error: %+v", ev.Err)
		}
	}
}
