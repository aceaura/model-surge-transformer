package chatcompletions

import (
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR28ChatCodePriorityOverType(t *testing.T) {
	dec := newStreamDecoder()
	events, err := dec.Feed("",
		`{"error":{"type":"invalid_request_error","code":"context_length_exceeded","message":"too long"}}`)
	if err != nil {
		t.Fatalf("Feed: %v", err)
	}
	if len(events) != 1 || events[0].Type != ir.EvError || events[0].Err == nil {
		t.Fatalf("expected error event, got %#v", events)
	}
	e := events[0].Err
	if e.Kind != ir.ErrContextExceeded || e.Code != "context_length_exceeded" {
		t.Fatalf("code must win over type: kind=%v code=%q", e.Kind, e.Code)
	}
}

func TestR28ChatNumericCodeStreamAndNonStream(t *testing.T) {
	dec := newStreamDecoder()
	events, err := dec.Feed("", `{"error":{"code":429,"message":"rate limited"}}`)
	if err != nil {
		t.Fatalf("numeric code stream chunk must decode: %v", err)
	}
	if len(events) != 1 || events[0].Type != ir.EvError || events[0].Err == nil {
		t.Fatalf("expected error event, got %#v", events)
	}
	if e := events[0].Err; e.Kind != ir.ErrRateLimit || e.StatusCode != 429 || e.Code != "429" {
		t.Fatalf("unexpected stream error: %+v", e)
	}

	_, err = DecodeResponse([]byte(`{"id":"c1","choices":[],"error":{"code":401,"message":"bad key"}}`))
	ie, ok := err.(*ir.Error)
	if !ok || ie.Kind != ir.ErrAuth || ie.StatusCode != 401 || ie.Code != "401" {
		t.Fatalf("non-stream numeric code error must surface: %v (%T)", err, err)
	}

	// 无 message 仅有 code 的流内错误同样不得漏检
	dec2 := newStreamDecoder()
	events2, err := dec2.Feed("", `{"error":{"code":"context_length_exceeded"}}`)
	if err != nil || len(events2) != 1 || events2[0].Err == nil {
		t.Fatalf("code-only error chunk must emit error: events=%#v err=%v", events2, err)
	}
	if events2[0].Err.Kind != ir.ErrContextExceeded || events2[0].Err.Message == "" {
		t.Fatalf("code-only error chunk wrong kind/msg: %+v", events2[0].Err)
	}
}
