package anthropic

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestAnthropicStreamDocumentedErrorTypesBackfillHTTPStatus(t *testing.T) {
	cases := []struct {
		typ        string
		msg        string
		wantKind   ir.ErrorKind
		wantStatus int
		wantType   string
	}{
		{"request_too_large", "Request too large", ir.ErrContextExceeded, 413, "invalid_request_error"},
		{"request_too_large", "Request exceeds the maximum size", ir.ErrContextExceeded, 413, "invalid_request_error"},
		{"permission_error", "Your API key does not have permission to use this model", ir.ErrAuth, 403, "permission_error"},
		{"conflict_error", "Concurrent request conflict", ir.ErrInvalidRequest, 409, "invalid_request_error"},
	}
	for _, tc := range cases {
		d := newStreamDecoder()
		evs, err := d.Feed("error", `{"type":"error","error":{"type":"`+tc.typ+`","message":"`+tc.msg+`"}}`)
		if err != nil || len(evs) != 1 || evs[0].Err == nil {
			t.Fatalf("%s Feed evs=%+v err=%v", tc.typ, evs, err)
		}
		ie := evs[0].Err
		if ie.Kind != tc.wantKind || ie.StatusCode != tc.wantStatus || ie.Retryable {
			t.Errorf("%s (%q): got kind=%s status=%d retryable=%v, want %s/%d/false",
				tc.typ, tc.msg, ie.Kind, ie.StatusCode, ie.Retryable, tc.wantKind, tc.wantStatus)
		}
		st, body := RenderError(ie)
		if st != tc.wantStatus {
			t.Errorf("%s RenderError HTTP=%d body=%s want %d", tc.typ, st, body, tc.wantStatus)
		}
		var env struct {
			Error struct {
				Type string `json:"type"`
			} `json:"error"`
		}
		json.Unmarshal(body, &env)
		if env.Error.Type != tc.wantType {
			t.Errorf("%s error.type=%s want %s (body=%s)", tc.typ, env.Error.Type, tc.wantType, body)
		}
	}
}

func TestAnthropicStreamErrorKindMatchesNonStreamHTTPPathAndChat(t *testing.T) {
	pairs := []struct {
		typ  string
		http int
	}{
		{"request_too_large", 413}, {"permission_error", 403}, {"conflict_error", 409},
		{"timeout_error", 408}, {"overloaded_error", 529}, {"rate_limit_error", 429},
	}
	for _, p := range pairs {
		raw := `{"type":"error","error":{"type":"` + p.typ + `","message":"upstream failed"}}`
		d := newStreamDecoder()
		evs, err := d.Feed("error", raw)
		if err != nil || len(evs) == 0 || evs[0].Err == nil {
			t.Fatalf("%s no stream error event: %v", p.typ, err)
		}
		ie := evs[0].Err
		he := DecodeError(p.http, nil, []byte(`{"type":"error","error":{"type":"`+p.typ+`","message":"upstream failed"}}`))
		if he == nil {
			t.Fatalf("DecodeError nil for %d", p.http)
		}
		if ie.Kind != he.Kind {
			t.Errorf("%s stream Kind=%s nonstream Kind=%s", p.typ, ie.Kind, he.Kind)
		}
	}
}
