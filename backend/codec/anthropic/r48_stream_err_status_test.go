package anthropic

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR48StreamErrorStatusAndTypeRoundTrip(t *testing.T) {
	cases := []struct {
		typ        string
		wantKind   ir.ErrorKind
		wantStatus int
		wantType   string
	}{
		{"timeout_error", ir.ErrTimeout, 504, "timeout_error"},
		{"billing_error", ir.ErrRateLimit, 429, "billing_error"},
		{"overloaded_error", ir.ErrUpstream, 529, "overloaded_error"},
	}
	for _, tc := range cases {
		t.Run(tc.typ, func(t *testing.T) {
			d := newStreamDecoder()
			evs, err := d.Feed("error", `{"type":"error","error":{"type":"`+tc.typ+`","message":"upstream failed"}}`)
			if err != nil {
				t.Fatal(err)
			}
			if len(evs) != 1 || evs[0].Err == nil {
				t.Fatalf("expected one error event, got %+v", evs)
			}
			ie := evs[0].Err
			if ie.Kind != tc.wantKind {
				t.Fatalf("kind = %q, want %q", ie.Kind, tc.wantKind)
			}
			status, body := RenderError(ie)
			if status != tc.wantStatus {
				t.Fatalf("RenderError status = %d, want %d (body=%s)", status, tc.wantStatus, body)
			}
			var env struct {
				Type  string `json:"type"`
				Error struct {
					Type string `json:"type"`
				} `json:"error"`
			}
			if err := json.Unmarshal(body, &env); err != nil {
				t.Fatal(err)
			}
			if env.Type != "error" || env.Error.Type != tc.wantType {
				t.Fatalf("rendered envelope type = %+v, want %q", env, tc.wantType)
			}
		})
	}
}
