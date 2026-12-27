package anthropic

import (
	"encoding/json"
	"testing"
)

func TestR51RenderErrorReconcilesTypeWithHTTPStatusClass(t *testing.T) {
	cases := []struct {
		upType     string
		httpStatus int
		wantType   string
	}{
		{"rate_limit_error", 500, "api_error"},
		{"invalid_request_error", 502, "api_error"},
		{"authentication_error", 503, "api_error"},
		{"rate_limit_error", 504, "timeout_error"},
		{"invalid_request_error", 529, "overloaded_error"},
		{"api_error", 401, "authentication_error"},
		{"overloaded_error", 403, "permission_error"},
		{"timeout_error", 404, "not_found_error"},
		{"api_error", 429, "rate_limit_error"},
		{"api_error", 400, "invalid_request_error"},
		{"overloaded_error", 413, "invalid_request_error"},
		// 同侧不冲突的保留原值。
		{"invalid_request_error", 413, "invalid_request_error"},
		{"billing_error", 402, "billing_error"},
		{"billing_error", 429, "billing_error"},
		{"overloaded_error", 503, "overloaded_error"},
		{"overloaded_error", 529, "overloaded_error"},
		{"rate_limit_error", 429, "rate_limit_error"},
	}
	for _, tc := range cases {
		body := `{"type":"error","error":{"type":"` + tc.upType + `","message":"upstream boom"}}`
		ie := DecodeError(tc.httpStatus, nil, []byte(body))
		st, out := RenderError(ie)
		var env struct {
			Error struct {
				Type string `json:"type"`
			} `json:"error"`
		}
		if err := json.Unmarshal(out, &env); err != nil {
			t.Fatal(err)
		}
		if st != tc.httpStatus || env.Error.Type != tc.wantType {
			t.Errorf("up(%d, %s) -> status=%d type=%q, want (%d, %s)",
				tc.httpStatus, tc.upType, st, env.Error.Type, tc.httpStatus, tc.wantType)
		}
		if !anthropicErrorTypes[env.Error.Type] {
			t.Errorf("type %q 不在官方九值封闭集内", env.Error.Type)
		}
	}
}
