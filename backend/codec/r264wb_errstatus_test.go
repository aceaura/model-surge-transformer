package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r264wbStreamErr(t *testing.T, proto, event, data string) *ir.Error {
	t.Helper()
	out, ok := codec.Outbound(proto)
	if !ok {
		t.Fatalf("%s outbound missing", proto)
	}
	sd := out.(interface{ NewStreamDecoder() codec.StreamDecoder }).NewStreamDecoder()
	evs, err := sd.Feed(event, data)
	if err != nil {
		t.Fatalf("%s Feed(%s): %v", proto, event, err)
	}
	for _, ev := range evs {
		if ev.Err != nil {
			return ev.Err
		}
	}
	t.Fatalf("%s Feed(%s) produced no EvError: %+v", proto, event, evs)
	return nil
}

func r264wbAnthType(t *testing.T, body []byte) string {
	t.Helper()
	var env struct {
		Error struct {
			Type string `json:"type"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("unmarshal anthropic error body: %v", err)
	}
	return env.Error.Type
}

func TestR264WBMidStreamDocumentedErrorStatusBackfill(t *testing.T) {
	cases := []struct {
		name      string
		proto     string
		event     string
		data      string
		wantKind  ir.ErrorKind
		wantSt    int
		wantAnthT string
	}{
		{
			"chat permission_error code+type", codec.ProtocolChatCompletions, "error",
			`{"error":{"type":"permission_error","code":"permission_error","message":"Your API key does not have permission to use this model"}}`,
			ir.ErrAuth, 403, "permission_error",
		},
		{
			"chat permission_error type only", codec.ProtocolChatCompletions, "error",
			`{"error":{"type":"permission_error","message":"Your API key does not have permission to use this model"}}`,
			ir.ErrAuth, 403, "permission_error",
		},
		{
			"chat request_too_large code", codec.ProtocolChatCompletions, "error",
			`{"error":{"type":"invalid_request_error","code":"request_too_large","message":"Request too large"}}`,
			ir.ErrContextExceeded, 413, "invalid_request_error",
		},
		{
			"chat conflict_error code", codec.ProtocolChatCompletions, "error",
			`{"error":{"type":"conflict_error","code":"conflict_error","message":"Concurrent request conflict"}}`,
			ir.ErrInvalidRequest, 409, "",
		},
		{
			"responses permission_error failed", codec.ProtocolResponses, "response.failed",
			`{"type":"response.failed","response":{"id":"resp_perm1","status":"failed","error":{"code":"permission_error","type":"permission_error","message":"Your API key does not have permission"}}}`,
			ir.ErrAuth, 403, "permission_error",
		},
		{
			"responses request_too_large failed", codec.ProtocolResponses, "response.failed",
			`{"type":"response.failed","response":{"id":"resp_big1","status":"failed","error":{"code":"request_too_large","type":"invalid_request_error","message":"Request too large"}}}`,
			ir.ErrContextExceeded, 413, "",
		},
		{
			"responses conflict_error failed", codec.ProtocolResponses, "response.failed",
			`{"type":"response.failed","response":{"id":"resp_conf1","status":"failed","error":{"code":"conflict_error","type":"conflict_error","message":"Concurrent request conflict"}}}`,
			ir.ErrInvalidRequest, 409, "",
		},
	}
	for _, tc := range cases {
		ie := r264wbStreamErr(t, tc.proto, tc.event, tc.data)
		if ie.Kind != tc.wantKind || ie.StatusCode != tc.wantSt {
			t.Errorf("%s: IR err kind=%s status=%d, want kind=%s status=%d", tc.name, ie.Kind, ie.StatusCode, tc.wantKind, tc.wantSt)
		}
		ast, ab := anthropic.RenderError(ie)
		if ast != tc.wantSt {
			t.Errorf("%s: anthropic RenderError HTTP=%d, want %d (body=%s)", tc.name, ast, tc.wantSt, ab)
		}
		if tc.wantAnthT != "" && r264wbAnthType(t, ab) != tc.wantAnthT {
			t.Errorf("%s: anthropic error.type=%s, want %s (body=%s)", tc.name, r264wbAnthType(t, ab), tc.wantAnthT, ab)
		}
		cst, _ := chatcompletions.RenderError(ie)
		if cst != tc.wantSt {
			t.Errorf("%s: chat RenderError HTTP=%d, want %d", tc.name, cst, tc.wantSt)
		}
	}
}

func TestR264WBMidStreamErrorStatusPositiveControls(t *testing.T) {
	// rate_limit_error stream frames still render 429 rate_limit_error.
	ie := r264wbStreamErr(t, codec.ProtocolChatCompletions, "error",
		`{"error":{"type":"rate_limit_error","code":"rate_limit_error","message":"slow down"}}`)
	ast, ab := anthropic.RenderError(ie)
	if ast != 429 || !strings.Contains(string(ab), `"rate_limit_error"`) {
		t.Fatalf("rate_limit_error render changed: st=%d body=%s", ast, ab)
	}
	cst, _ := chatcompletions.RenderError(ie)
	if cst != 429 {
		t.Fatalf("chat rate_limit_error HTTP=%d, want 429", cst)
	}
	// Generic invalid_request_error keeps HTTP 400 (not widened to 403/409/413).
	ie = r264wbStreamErr(t, codec.ProtocolResponses, "response.failed",
		`{"type":"response.failed","response":{"id":"resp_bad1","status":"failed","error":{"code":"invalid_prompt","type":"invalid_request_error","message":"bad prompt"}}}`)
	ast, _ = anthropic.RenderError(ie)
	cst, _ = chatcompletions.RenderError(ie)
	if ast != 400 || cst != 400 {
		t.Fatalf("invalid_prompt render changed: anth=%d chat=%d", ast, cst)
	}
	// Real HTTP status passed into non-stream error decode is preserved, not rewritten.
	out, _ := codec.Outbound(codec.ProtocolChatCompletions)
	he := out.DecodeError(400, nil, []byte(`{"error":{"type":"invalid_request_error","code":"request_too_large","message":"too large"}}`))
	if he == nil || he.StatusCode != 400 {
		t.Fatalf("non-stream HTTP 400 overwritten: %+v", he)
	}
}
