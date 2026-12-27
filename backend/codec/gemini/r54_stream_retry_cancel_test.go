package gemini

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR54StreamErrorExtractsRetryInfoFromDetails(t *testing.T) {
	d := newStreamDecoder()
	evs, err := d.Feed("", `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"quota exceeded","details":[{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"45s"}]}}`)
	if err != nil {
		t.Fatal(err)
	}
	var e *ir.Error
	for _, ev := range evs {
		if ev.Type == ir.EvError {
			e = ev.Err
		}
	}
	if e == nil {
		t.Fatalf("流内错误帧未发出 EvError: %+v", evs)
	}
	if e.Kind != ir.ErrRateLimit {
		t.Errorf("Kind = %s, want rate_limit", e.Kind)
	}
	if e.RetryAfter.IsZero() {
		t.Fatalf("流内 RetryInfo.retryDelay 丢失")
	}
	diff := time.Until(e.RetryAfter)
	if diff < 40*time.Second || diff > 50*time.Second {
		t.Errorf("RetryAfter 剩余 = %v，期望约 45s", diff)
	}
	if st := d.TerminalInfo().State; st != ir.TerminalFailed {
		t.Errorf("TerminalInfo.State = %s, want failed", st)
	}
}

func TestR54NonStreamBodyRetryInfoMergesWithHeaderEarliest(t *testing.T) {
	// 既有契约：头与体取更早者。convertError 统一写 RetryInfo 后，非流仍遵守该契约。
	h := http.Header{}
	h.Set("Retry-After", "5")
	body := []byte(`{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"quota","details":[{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"120s"}]}}`)
	e := DecodeError(429, h, body)
	if e.RetryAfter.IsZero() {
		t.Fatal("RetryAfter 为空")
	}
	d := time.Until(e.RetryAfter)
	if d < 0 || d > 10*time.Second {
		t.Errorf("头(5s)早于体内 RetryInfo(120s) 时应采信头，实际剩余 %v", d)
	}

	h2 := http.Header{}
	h2.Set("Retry-After", "300")
	e2 := DecodeError(429, h2, body)
	d2 := time.Until(e2.RetryAfter)
	if d2 < 110*time.Second || d2 > 125*time.Second {
		t.Errorf("体内 RetryInfo(120s) 早于头(300s) 时应采信体，实际剩余 %v", d2)
	}
}

func TestR54UpstreamCancelledMapsToErrCanceledAndTerminalCanceled(t *testing.T) {
	d := newStreamDecoder()
	evs, err := d.Feed("", `{"error":{"status":"CANCELLED","message":"request cancelled by client"}}`)
	if err != nil {
		t.Fatal(err)
	}
	var e *ir.Error
	for _, ev := range evs {
		if ev.Type == ir.EvError {
			e = ev.Err
		}
	}
	if e == nil || e.Kind != ir.ErrCanceled || e.Retryable {
		t.Fatalf("CANCELLED 应映射为不可重试 ErrCanceled: %+v", e)
	}
	if e.StatusCode != 0 {
		t.Errorf("未给数值 code 时 StatusCode 应为 0，实得 %d", e.StatusCode)
	}
	if st := d.TerminalInfo().State; st != ir.TerminalCanceled {
		t.Errorf("TerminalInfo.State = %s, want canceled", st)
	}

	e2 := DecodeError(499, nil, []byte(`{"error":{"code":499,"status":"CANCELLED","message":"closed"}}`))
	if e2.Kind != ir.ErrCanceled {
		t.Errorf("HTTP 499 Kind = %s, want ErrCanceled", e2.Kind)
	}
	if st := codec.StatusForKind(ir.ErrCanceled); st != 499 {
		t.Errorf("StatusForKind(ErrCanceled) = %d, want 499", st)
	}

	// Gemini 流错误渲染 CANCELLED：数值 code=499、status=CANCELLED，同族回读仍是 ErrCanceled。
	frames := RenderStreamError(ir.NewError(ir.ErrCanceled, 0, "", "boom"))
	if len(frames) != 1 {
		t.Fatalf("RenderStreamError frames = %d", len(frames))
	}
	data := strings.TrimSpace(strings.TrimPrefix(string(frames[0]), "data:"))
	var wire struct {
		Error struct {
			Code   int    `json:"code"`
			Status string `json:"status"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(data), &wire); err != nil {
		t.Fatal(err)
	}
	if wire.Error.Code != 499 || wire.Error.Status != "CANCELLED" {
		t.Errorf("渲染出的 CANCELLED 帧 = code:%d status:%q，期望 499/CANCELLED", wire.Error.Code, wire.Error.Status)
	}
	back := convertError(0, &wireError{Code: wire.Error.Code, Status: wire.Error.Status})
	if back.Kind != ir.ErrCanceled {
		t.Errorf("回读 Kind = %s, want ErrCanceled", back.Kind)
	}
}

func TestR54ConvertErrorHTTPConflictAndGRPCCode(t *testing.T) {
	err := convertError(0, &wireError{Code: 3, Status: "INVALID_ARGUMENT", Message: "bad field"})
	if err.Kind != ir.ErrInvalidRequest {
		t.Errorf("INVALID_ARGUMENT Kind = %s", err.Kind)
	}
	if err.StatusCode == 3 {
		t.Errorf("裸 gRPC code=3 不应直接落 StatusCode=%d", err.StatusCode)
	}

	c := convertError(0, &wireError{Code: 503, Status: "INVALID_ARGUMENT", Message: "conflict"})
	if c.Kind != ir.ErrUpstream || c.StatusCode != 503 {
		t.Errorf("503 + INVALID_ARGUMENT 冲突调和 = (%s, %d)，期望 (upstream, 503)", c.Kind, c.StatusCode)
	}

	d := convertError(0, &wireError{Code: 504, Status: "DEADLINE_EXCEEDED", Message: "deadline"})
	if d.Kind != ir.ErrTimeout {
		t.Errorf("504 + DEADLINE_EXCEEDED Kind = %s, want timeout", d.Kind)
	}
}
