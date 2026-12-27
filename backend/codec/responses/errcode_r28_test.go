package responses

import (
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR28StreamNumericCodeNotSkipped(t *testing.T) {
	dec := newStreamDecoder()
	events, err := dec.Feed("error",
		`{"type":"error","error":{"code":429,"type":"rate_limit_error","message":"too many requests"}}`)
	if err != nil {
		t.Fatalf("numeric code frame must not be rejected as bad frame: %v", err)
	}
	if len(events) != 1 || events[0].Type != ir.EvError || events[0].Err == nil {
		t.Fatalf("expected one error event, got %#v", events)
	}
	e := events[0].Err
	if e.Kind != ir.ErrRateLimit || e.StatusCode != 429 || e.Code != "429" || e.Message != "too many requests" {
		t.Fatalf("unexpected error: kind=%v status=%d code=%q msg=%q", e.Kind, e.StatusCode, e.Code, e.Message)
	}
}

func TestR28StreamFlatNumericCodeNoMessage(t *testing.T) {
	dec := newStreamDecoder()
	events, err := dec.Feed("error", `{"type":"error","code":401}`)
	if err != nil {
		t.Fatalf("flat numeric code frame must decode: %v", err)
	}
	if len(events) != 1 || events[0].Err == nil {
		t.Fatalf("expected error event, got %#v", events)
	}
	e := events[0].Err
	if e.Kind != ir.ErrAuth || e.StatusCode != 401 || e.Code != "401" || e.Message == "" {
		t.Fatalf("unexpected error: kind=%v status=%d code=%q msg=%q", e.Kind, e.StatusCode, e.Code, e.Message)
	}
}

func TestR28ResponseFailedNumericErrorCode(t *testing.T) {
	dec := newStreamDecoder()
	events, err := dec.Feed("response.failed",
		`{"type":"response.failed","response":{"id":"r1","status":"failed","error":{"code":429,"message":"rate limited"}}}`)
	if err != nil {
		t.Fatalf("response.failed with numeric code must decode: %v", err)
	}
	found := false
	for _, ev := range events {
		if ev.Type == ir.EvError && ev.Err != nil {
			found = true
			if ev.Err.Kind != ir.ErrRateLimit || ev.Err.StatusCode != 429 || ev.Err.Code != "429" {
				t.Fatalf("unexpected failed error: %+v", ev.Err)
			}
		}
	}
	if !found {
		t.Fatalf("no error event emitted: %#v", events)
	}
}

func TestR28StreamErrorThreeLayerMerge(t *testing.T) {
	// 顶层 error 只有 message；response.error 给出 code/type；平铺给出 param。
	events, err := newStreamDecoder().Feed("error",
		`{"type":"error","param":"max_tokens","error":{"message":"prompt exceeds context window"},`+
			`"response":{"error":{"code":"context_length_exceeded","type":"invalid_request_error"}}}`)
	if err != nil {
		t.Fatalf("Feed: %v", err)
	}
	if len(events) != 1 || events[0].Err == nil {
		t.Fatalf("expected one error event, got %#v", events)
	}
	e := events[0].Err
	if e.Kind != ir.ErrContextExceeded || e.Code != "context_length_exceeded" ||
		e.Message != "prompt exceeds context window" || e.Param != "max_tokens" {
		t.Fatalf("three-layer merge lost fields: kind=%v code=%q msg=%q param=%q",
			e.Kind, e.Code, e.Message, e.Param)
	}
}

func TestR28DecodeErrorGuardsAndNumericCode(t *testing.T) {
	e1 := DecodeError(400, nil, []byte(`{"error":{"type":"invalid_request_error","code":"context_length_exceeded"}}`))
	if e1.Kind != ir.ErrContextExceeded || e1.Code != "context_length_exceeded" || e1.Message == "" {
		t.Fatalf("message-less error body must classify by code: %+v", e1)
	}
	e2 := DecodeError(200, nil, []byte(`{"error":{"code":429}}`))
	if e2.Kind != ir.ErrRateLimit || e2.StatusCode != 429 || e2.Code != "429" || e2.Message == "" {
		t.Fatalf("numeric code body at status 200 must backfill status: %+v", e2)
	}
	// 非流式 failed response 内嵌数字 code
	_, _, err := DecodeResponseLossy([]byte(`{"id":"r1","status":"failed","error":{"code":429,"message":"slow"}}`))
	ie, ok := err.(*ir.Error)
	if !ok || ie.Kind != ir.ErrRateLimit {
		t.Fatalf("DecodeResponse failed with numeric code: %v (%T)", err, err)
	}
}
