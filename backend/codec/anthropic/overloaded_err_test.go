package anthropic

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// TestAnthropicOverloadedRoundTrip 验证 F-09 / G2：上游 Anthropic 529
// overloaded_error 解码为 IR 后编码回 Anthropic 客户端，type 保持
// overloaded_error（不退化成 api_error），HTTP 状态保留 529，流内 error 帧
// 位于已闭合块之后且不含 message_stop。
func TestAnthropicOverloadedRoundTrip(t *testing.T) {
	upstreamBody := `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`
	dec := DecodeError(529, nil, []byte(upstreamBody))
	if dec.Kind != ir.ErrUpstream || dec.Code != "overloaded_error" {
		t.Fatalf("DecodeError = %#v, want ErrUpstream/overloaded_error", dec)
	}
	status, body := RenderError(dec)
	if status != 529 {
		t.Fatalf("HTTP status = %d, want 529", status)
	}
	var env wireErrorEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatal(err)
	}
	if env.Type != "error" || env.Error.Type != "overloaded_error" || env.Error.Message != "Overloaded" {
		t.Fatalf("RenderError envelope = %+v", env)
	}

	// 流内过载错误帧：G2 序列（message_start + 块闭合 + event: error(overloaded_error)，无 message_stop）。
	e := newStreamEncoder()
	var all [][]byte
	for _, ev := range []ir.Event{
		{Type: ir.EvMessageStart, MessageID: "msg_ov1", Model: "claude-test"},
		{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockText}},
		{Type: ir.EvTextDelta, Index: 0, Text: "hi"},
		{Type: ir.EvError, Err: dec},
	} {
		out, err := e.Encode(ev)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, out...)
	}
	all = append(all, e.Finish()...)
	joined := string(bytesJoin(all))
	if !strings.Contains(joined, `"type":"overloaded_error"`) || strings.Contains(joined, `"type":"api_error"`) {
		t.Fatalf("流内过载 error.type 不对：%s", joined)
	}
	if strings.Index(joined, "content_block_stop") < 0 ||
		strings.Index(joined, "content_block_stop") > strings.Index(joined, `"type":"overloaded_error"`) {
		t.Fatalf("块闭合须在 error 帧之前：%s", joined)
	}
	if strings.Contains(joined, "message_stop") {
		t.Fatalf("错误流绝不能补 message_stop：%s", joined)
	}

	// 9 值白名单外或特判矩阵。
	cases := []struct {
		err  *ir.Error
		want string
	}{
		{ir.NewError(ir.ErrUpstream, 529, "", "ov"), "overloaded_error"},
		{ir.NewError(ir.ErrAuth, 403, "", "forbidden"), "permission_error"},
		{ir.NewError(ir.ErrTimeout, 0, "", "timeout"), "timeout_error"},
		{ir.NewError(ir.ErrContextExceeded, 400, "", "ctx"), "invalid_request_error"},
		{func() *ir.Error { e := ir.NewError(ir.ErrUpstream, 500, "billing_error", "bill"); return e }(), "billing_error"},
	}
	for i, tc := range cases {
		if got := anthropicErrorType(tc.err); got != tc.want {
			t.Errorf("case %d: anthropicErrorType = %q, want %q", i, got, tc.want)
		}
	}
}

func bytesJoin(bs [][]byte) []byte {
	var out []byte
	for _, b := range bs {
		out = append(out, b...)
	}
	return out
}
