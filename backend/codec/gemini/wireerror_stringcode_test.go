package gemini

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestGeminiStreamErrorWithStringCodeNotSwallowedAsBadFrame(t *testing.T) {
	cases := []struct {
		name    string
		frame   string
		wantMsg string
	}{
		{
			"named_string_code",
			`{"error":{"message":"Too many requests","type":"rate_limit_exceeded","code":"rate_limit_exceeded"}}`,
			"Too many requests",
		},
		{
			"numeric_string_code",
			`{"error":{"code":"429","message":"Resource exhausted","status":"RESOURCE_EXHAUSTED"}}`,
			"Resource exhausted",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newStreamDecoder()
			evs, err := d.Feed("", tc.frame)
			if err != nil {
				t.Fatalf("Feed returned err: %v", err)
			}
			if len(evs) != 1 || evs[0].Type != ir.EvError || evs[0].Err == nil {
				t.Fatalf("expected 1 EvError immediately, got %+v", evs)
			}
			ie := evs[0].Err
			if ie.Kind != ir.ErrRateLimit || ie.StatusCode != 429 {
				t.Errorf("err kind=%q status=%d, want rate_limit 429 (msg=%s)", ie.Kind, ie.StatusCode, ie.Message)
			}
			if !strings.Contains(ie.Message, tc.wantMsg) {
				t.Errorf("err message %q missing %q", ie.Message, tc.wantMsg)
			}
			if strings.Contains(ie.Message, "prematurely") {
				t.Errorf("got premature eof message instead of real upstream error: %s", ie.Message)
			}
			notes := strings.Join(d.Notes(), "\n")
			if strings.Contains(notes, "malformed stream frame") {
				t.Errorf("error frame counted as malformed bad frame: %s", notes)
			}
			if fin := d.Finish(); len(fin) != 0 {
				t.Errorf("Finish after error frame emitted extra events: %+v", fin)
			}
		})
	}
}

func TestGeminiNonStreamErrorWithStringCodeClassifiedRateLimit(t *testing.T) {
	bodies := []string{
		`{"error":{"message":"Too many requests","type":"rate_limit_exceeded","code":"rate_limit_exceeded"}}`,
		`{"error":{"code":"429","message":"Resource exhausted","status":"RESOURCE_EXHAUSTED"}}`,
	}
	for _, body := range bodies {
		_, err := DecodeResponse([]byte(body))
		if err == nil {
			t.Fatalf("expected error for %s, got nil", body)
		}
		ie, ok := err.(*ir.Error)
		if !ok {
			t.Fatalf("err type %T, want *ir.Error", err)
		}
		if ie.Kind != ir.ErrRateLimit || ie.StatusCode != 429 {
			t.Errorf("body=%s: kind=%q status=%d msg=%q, want rate_limit 429", body, ie.Kind, ie.StatusCode, ie.Message)
		}
		if strings.Contains(ie.Message, "undecodable response") {
			t.Errorf("body=%s: misreported as undecodable: %s", body, ie.Message)
		}

		_, _, lerr := DecodeResponseLossy([]byte(body))
		lie, ok := lerr.(*ir.Error)
		if !ok || lie.Kind != ir.ErrRateLimit || lie.StatusCode != 429 {
			t.Errorf("DecodeResponseLossy body=%s: got %#v, want rate_limit 429", body, lerr)
		}
	}
}

func TestGeminiWireErrorUnmarshalAndMarshalContract(t *testing.T) {
	// Numeric code stays numeric int, CodeStr empty.
	var e wireError
	if err := json.Unmarshal([]byte(`{"code":429,"message":"m","status":"RESOURCE_EXHAUSTED"}`), &e); err != nil {
		t.Fatal(err)
	}
	if e.Code != 429 || e.Message != "m" || e.Status != "RESOURCE_EXHAUSTED" {
		t.Errorf("numeric unmarshal mismatch: %+v", e)
	}

	// Numeric string normalizes Code.
	var es wireError
	if err := json.Unmarshal([]byte(`{"code":"429","message":"m"}`), &es); err != nil {
		t.Fatal(err)
	}
	if es.Code != 429 {
		t.Errorf("numeric string code did not normalize to 429: %+v", es)
	}

	// Marshal still emits numeric code only (no codeStr leak, no MarshalJSON override).
	b, err := json.Marshal(wireError{Code: 429, Message: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"code":429`) || strings.Contains(string(b), "CodeStr") || strings.Contains(string(b), "codeStr") {
		t.Errorf("unexpected marshal output: %s", b)
	}

	// Malformed non-scalar code still errors (so bad frame classification still applies).
	var bad wireError
	if err := json.Unmarshal([]byte(`{"code":{"x":1},"message":"m"}`), &bad); err == nil {
		t.Error("object code should fail unmarshal")
	}
}
