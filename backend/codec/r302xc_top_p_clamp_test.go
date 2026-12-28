package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// r302xcShapeRequest 是一份最小合法 IR 请求，采样参数测试在其上叠加 TopP。
func r302xcShapeRequest() *ir.Request {
	return &ir.Request{
		Model:     "native",
		MaxTokens: 8192,
		Messages: []ir.Message{
			{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}},
		},
	}
}

// r302xcLossyOf 走与生产一致的 EncodeRequestLossy（内部 ShapeRequest），
// 返回出站请求体与有损注记。
func r302xcLossyOf(t *testing.T, out string, req *ir.Request) ([]byte, []string) {
	t.Helper()
	oc, ok := codec.Outbound(out)
	if !ok {
		t.Fatalf("outbound %q not registered", out)
	}
	le, ok := oc.(codec.LossyEncoder)
	if !ok {
		t.Fatalf("outbound %q must implement LossyEncoder", out)
	}
	body, notes, err := le.EncodeRequestLossy(req.Clone())
	if err != nil {
		t.Fatalf("%s EncodeRequestLossy: %v", out, err)
	}
	return body, notes
}

// r302xcTopP 从出站请求体取 top_p：gemini 装在 generationConfig.topP，
// 其余三族在顶层 top_p。第二返回值为假表示该协议没写出该字段。
func r302xcTopP(t *testing.T, out string, body []byte) (float64, bool) {
	t.Helper()
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil {
		t.Fatalf("%s: body not JSON: %v\n%s", out, err, body)
	}
	key := "top_p"
	if cfg, ok := obj["generationConfig"].(map[string]any); ok {
		obj = cfg
		key = "topP"
	}
	v, ok := obj[key]
	if !ok {
		return 0, false
	}
	f, ok := v.(float64)
	if !ok {
		t.Fatalf("%s: %s not a number: %#v", out, key, v)
	}
	return f, true
}

func r302xcHasNote(notes []string, sub string) bool {
	for _, n := range notes {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

// TestR302XCTopPClampedToProbabilityMaximum 是核心失败断言：top_p 是累计概率
// 质量阈值，四族合法域同为 [0,1]。客户端发 1.5（某些兼容端点习惯）被调度到任一
// 族都会换不可重试 400。修复前原样透传（FAIL），修复后夹到 1 并报有损注记（PASS）。
func TestR302XCTopPClampedToProbabilityMaximum(t *testing.T) {
	const asked = 1.5
	for _, out := range codec.OutboundNames() {
		req := r302xcShapeRequest()
		v := asked
		req.TopP = &v
		body, notes := r302xcLossyOf(t, out, req)
		got, present := r302xcTopP(t, out, body)
		if !present {
			t.Fatalf("%s: top_p not written at all", out)
		}
		if got != 1.0 {
			t.Errorf("%s: top_p = %g, want clamped to 1 (asked %g); body=%s", out, got, asked, body)
		}
		if !r302xcHasNote(notes, "top_p") {
			t.Errorf("%s: expected a top_p clamp loss note, got %v", out, notes)
		}
	}
}

// TestR302XCTopPNegativeClampedToZero 负 top_p 同样非法，夹到 0。
func TestR302XCTopPNegativeClampedToZero(t *testing.T) {
	for _, out := range codec.OutboundNames() {
		req := r302xcShapeRequest()
		v := -0.5
		req.TopP = &v
		body, notes := r302xcLossyOf(t, out, req)
		got, present := r302xcTopP(t, out, body)
		if !present || got != 0.0 {
			t.Errorf("%s: top_p = %g (present=%v), want clamped to 0; body=%s", out, got, present, body)
		}
		if !r302xcHasNote(notes, "top_p") {
			t.Errorf("%s: expected a top_p clamp loss note, got %v", out, notes)
		}
	}
}

// TestR302XCTopPInRangeUnchanged 是对照：区间内取值原样透传，不产夹紧注记。
func TestR302XCTopPInRangeUnchanged(t *testing.T) {
	for _, out := range codec.OutboundNames() {
		req := r302xcShapeRequest()
		v := 0.9
		req.TopP = &v
		body, notes := r302xcLossyOf(t, out, req)
		got, present := r302xcTopP(t, out, body)
		if !present || got != 0.9 {
			t.Errorf("%s: in-range top_p = %g (present=%v), want 0.9 unchanged", out, got, present)
		}
		if r302xcHasNote(notes, "clamped") && r302xcHasNote(notes, "top_p") {
			t.Errorf("%s: in-range top_p must not produce a clamp note, got %v", out, notes)
		}
	}
}

// TestR302XCTopPExplicitZeroPreserved 是对照：显式 0（贪婪核采样）与缺席语义
// 不同，必须保留为 0 而非被当成缺省剥掉，也不产夹紧注记。
func TestR302XCTopPExplicitZeroPreserved(t *testing.T) {
	for _, out := range codec.OutboundNames() {
		req := r302xcShapeRequest()
		v := 0.0
		req.TopP = &v
		body, _ := r302xcLossyOf(t, out, req)
		got, present := r302xcTopP(t, out, body)
		if !present || got != 0.0 {
			t.Errorf("%s: explicit zero top_p = %g (present=%v), want 0 preserved", out, got, present)
		}
	}
}

// TestR302XCTopPAbsentStaysAbsent 是对照：客户端没给 top_p 时出站不写该字段。
func TestR302XCTopPAbsentStaysAbsent(t *testing.T) {
	for _, out := range codec.OutboundNames() {
		req := r302xcShapeRequest()
		body, _ := r302xcLossyOf(t, out, req)
		if _, present := r302xcTopP(t, out, body); present {
			t.Errorf("%s: absent top_p must not be written; body=%s", out, body)
		}
	}
}
