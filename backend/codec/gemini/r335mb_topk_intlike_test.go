package gemini

// Placement: backend/codec/gemini/r335mb_topk_intlike_test.go
//
// W27 Lane B：gemini 入站 topK 是 proto int32。官方 google-genai SDK 的
// top_k 注解为 float，线上发等值浮点（40.0）必须照收；但带小数部分的值
// （40.5）与超出 int32 值域的值（1e30）protojson 一律拒收（上游 400
// INVALID_ARGUMENT）。此前 parseGeminiIntLike 用 math.Round 静默取整：
// 40.5→41、0.4→0 悄悄改写客户端采样参数，1e30 再经 int() 溢出成
// -9223372036854775808。值域保真要求这两类如实拒绝而不是静默改值。

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// r335mbReqBody 拼一份最小合法 gemini 请求，generationConfig 由 raw 给定。
func r335mbReqBody(cfgRaw string) []byte {
	return []byte(`{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":` + cfgRaw + `}`)
}

// r335mbDecodeErr 断言 DecodeRequest 返回 400 INVALID_ARGUMENT 的 ir.Error。
func r335mbDecodeErr(t *testing.T, body []byte) {
	t.Helper()
	req, err := DecodeRequest(body)
	if err == nil {
		t.Fatalf("DecodeRequest accepted invalid topK, req.TopK=%v (body=%s)", req.TopK, body)
	}
	ie, ok := err.(*ir.Error)
	if !ok {
		t.Fatalf("error type %T, want *ir.Error: %v", err, err)
	}
	if ie.StatusCode != 400 || ie.Code != "INVALID_ARGUMENT" {
		t.Errorf("error = %d/%s, want 400/INVALID_ARGUMENT (%v)", ie.StatusCode, ie.Code, ie)
	}
}

// TestR335MBTopKFractionalRejected 是核心回归：带小数部分的 topK 必须拒收，
// 不得静默取整改写采样参数。修复前 40.5 被 round 成 41、0.4 成 0，请求照发。
func TestR335MBTopKFractionalRejected(t *testing.T) {
	for _, cfg := range []string{
		`{"topK":40.5}`,
		`{"topK":0.4}`,
		`{"topK":-3.7}`,
		`{"top_k":25.5}`,
	} {
		t.Run(cfg, func(t *testing.T) {
			r335mbDecodeErr(t, r335mbReqBody(cfg))
		})
	}
}

// TestR335MBTopKOutOfRangeRejected 是核心回归：超出 int32 值域的整值浮点
// 必须拒收。修复前 1e30 经 int() 溢出成负数顶替原值。
func TestR335MBTopKOutOfRangeRejected(t *testing.T) {
	for _, cfg := range []string{
		`{"topK":1e30}`,
		`{"topK":3000000000}`,
		`{"topK":-3000000000}`,
	} {
		t.Run(cfg, func(t *testing.T) {
			r335mbDecodeErr(t, r335mbReqBody(cfg))
		})
	}
}

// TestR335MBTopKIntegerLikeStillAccepted 是对照组：整数与等值浮点
// （官方 SDK 真实线上形态）以及 int32 边界值必须原值照收，修复前后都 PASS。
func TestR335MBTopKIntegerLikeStillAccepted(t *testing.T) {
	cases := []struct {
		cfg  string
		want int
	}{
		{`{"topK":40}`, 40},
		{`{"topK":40.0}`, 40},
		{`{"top_k":25.0}`, 25},
		{`{"topK":0}`, 0},
		{`{"topK":1}`, 1},
		{`{"topK":2147483647}`, 2147483647},
		{`{"topK":-2147483648}`, -2147483648},
	}
	for _, tc := range cases {
		t.Run(tc.cfg, func(t *testing.T) {
			req, err := DecodeRequest(r335mbReqBody(tc.cfg))
			if err != nil {
				t.Fatalf("DecodeRequest(%s): %v", tc.cfg, err)
			}
			if req.TopK == nil || *req.TopK != tc.want {
				t.Errorf("TopK = %v, want %d", req.TopK, tc.want)
			}
		})
	}
}

// TestR335MBTopKNullAndAbsentStayNil 是对照组：null 与缺席都解成未设置，
// 不得凭空造值，修复前后都 PASS。
func TestR335MBTopKNullAndAbsentStayNil(t *testing.T) {
	for _, cfg := range []string{`{"topK":null}`, `{}`} {
		t.Run(cfg, func(t *testing.T) {
			req, err := DecodeRequest(r335mbReqBody(cfg))
			if err != nil {
				t.Fatalf("DecodeRequest(%s): %v", cfg, err)
			}
			if req.TopK != nil {
				t.Errorf("TopK = %v, want nil", *req.TopK)
			}
		})
	}
}

// TestR335MBTopKFractionalUnit 直接在解析函数层钉住判据：等值浮点收下、
// 带小数与超界拒收。与入站层回归互为佐证。
func TestR335MBTopKFractionalUnit(t *testing.T) {
	for _, raw := range []string{"40", "40.0", "0", "-2147483648", "2147483647"} {
		v, err := parseGeminiIntLike(json.RawMessage(raw))
		if err != nil || v == nil {
			t.Errorf("parseGeminiIntLike(%s) = %v, %v; want value", raw, v, err)
		}
	}
	for _, raw := range []string{"40.5", "0.4", "-3.7", "1e30", "3000000000"} {
		v, err := parseGeminiIntLike(json.RawMessage(raw))
		if err == nil {
			t.Errorf("parseGeminiIntLike(%s) = %d, want error", raw, *v)
		}
	}
	// 非数值 JSON 仍按既有口径拒收。
	if _, err := parseGeminiIntLike(json.RawMessage(`"40"`)); err == nil {
		t.Error("string topK must be rejected")
	}
}
