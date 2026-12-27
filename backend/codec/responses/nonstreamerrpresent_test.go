package responses

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// status:"completed"/"incomplete" 外壳若携带非空 error 对象，上游实际已失败
//（部分中转把失败装在 2xx completed 里）；必须与流式 complete 的
// wireErrorPresent 判据一致按错误返回，不能洗成半截正常文本。
func TestDecodeResponseCompletedWithErrorEnvelopeReturnsError(t *testing.T) {
	for _, status := range []string{"completed", "incomplete", ""} {
		body := `{"id":"r1","status":"` + status + `","output":[{"type":"message","role":"assistant",` +
			`"content":[{"type":"output_text","text":"partial answer"}]}],` +
			`"error":{"code":"server_error","message":"upstream exploded"}}`
		resp, err := DecodeResponse([]byte(body))
		if err == nil || resp != nil {
			t.Fatalf("status=%q with error envelope decoded as success: resp=%+v err=%v", status, resp, err)
		}
		ie, ok := err.(*ir.Error)
		if !ok {
			t.Fatalf("want *ir.Error, got %T (%v)", err, err)
		}
		if !strings.Contains(ie.Message, "upstream exploded") {
			t.Errorf("error message lost detail: %q", ie.Message)
		}
	}
	// 无 error 或 error 为 null/空对象时照常解码，不误伤正常终态。
	for _, tail := range []string{`"error":null`, `"error":{}`, ``} {
		body := `{"id":"r1","status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"hi"}]}]`
		if tail != "" {
			body += "," + tail
		}
		body += "}"
		if _, err := DecodeResponse([]byte(body)); err != nil {
			t.Fatalf("clean terminal body with %s wrongly rejected: %v", tail, err)
		}
	}
}
