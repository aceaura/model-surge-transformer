package gemini

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// r305ycWire 是 Gemini generateContent 请求体里与本测试相关的子集。
type r305ycWire struct {
	GenerationConfig struct {
		MaxOutputTokens *int `json:"maxOutputTokens"`
		ThinkingConfig  *struct {
			ThinkingBudget  *int `json:"thinkingBudget"`
			IncludeThoughts bool `json:"includeThoughts"`
		} `json:"thinkingConfig"`
	} `json:"generationConfig"`
}

// r305ycEncode 走公共治理路径 EncodeRequestLossy（Clone→ShapeRequest→编码），
// 返回解析后的 wire 与有损注记。自包含 helper。
func r305ycEncode(t *testing.T, model string, maxTokens, budget int) (r305ycWire, []string) {
	t.Helper()
	oc, ok := codec.Outbound(codec.ProtocolGemini)
	if !ok {
		t.Fatal("gemini outbound missing")
	}
	le, ok := oc.(codec.LossyEncoder)
	if !ok {
		t.Fatal("gemini outbound does not implement codec.LossyEncoder")
	}
	req := &ir.Request{
		Model:     model,
		MaxTokens: maxTokens,
		Thinking:  &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), BudgetTokens: budget},
		Messages: []ir.Message{
			{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}},
		},
	}
	body, notes, err := le.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy error: %v", err)
	}
	var w r305ycWire
	if err := json.Unmarshal(body, &w); err != nil {
		t.Fatalf("undecodable gemini wire: %v\n%s", err, body)
	}
	return w, notes
}

// r305ycAssertHeadroom 钉住共享额度契约：思考预算必须严格低于输出上限，
// 否则思考吃光额度、正文 0 token 空回答。同时校验客户端输出上限被原样保留。
func r305ycAssertHeadroom(t *testing.T, w r305ycWire, wantMax int) {
	t.Helper()
	gc := w.GenerationConfig
	if wantMax > 0 {
		if gc.MaxOutputTokens == nil || *gc.MaxOutputTokens != wantMax {
			t.Fatalf("maxOutputTokens = %v, want %d (client quota must be preserved)", gc.MaxOutputTokens, wantMax)
		}
	}
	if gc.ThinkingConfig != nil && gc.ThinkingConfig.ThinkingBudget != nil && gc.MaxOutputTokens != nil {
		if *gc.ThinkingConfig.ThinkingBudget >= *gc.MaxOutputTokens {
			t.Fatalf("thinkingBudget %d >= maxOutputTokens %d: thinking would consume the entire output quota (empty answer)",
				*gc.ThinkingConfig.ThinkingBudget, *gc.MaxOutputTokens)
		}
	}
}

// 缺陷组：flash-lite 型号下限 512 把显式预算 100 抬到 512，>= 客户端上限 400。
// 修复前 thinkingBudget=512 / maxOutputTokens=400 → 空回答，本断言 FAIL。
// 修复后「低于上限」与「不低于下限」无解 → 关掉 thinking（不写 thinkingConfig）。
func TestR305YCFlashLiteFloorExceedsOutputQuota(t *testing.T) {
	w, _ := r305ycEncode(t, "gemini-2.5-flash-lite", 400, 100)
	r305ycAssertHeadroom(t, w, 400)
}

// 缺陷组：pro 型号下限 128 把显式预算 50 抬到 128，>= 客户端上限 100。
// 修复前 thinkingBudget=128 / maxOutputTokens=100 → 空回答，本断言 FAIL。
func TestR305YCProFloorExceedsOutputQuota(t *testing.T) {
	w, _ := r305ycEncode(t, "gemini-2.5-pro", 100, 50)
	r305ycAssertHeadroom(t, w, 100)
}

// 控制组：flash-lite 上限 600 容得下下限 512，预算 100 仍被夹到 512 且 512<600。
// 修复前后都应 PASS（型号下限夹紧照常工作，不被误关）。
func TestR305YCFlashLiteFloorFitsStillClamped(t *testing.T) {
	w, _ := r305ycEncode(t, "gemini-2.5-flash-lite", 600, 100)
	r305ycAssertHeadroom(t, w, 600)
	gc := w.GenerationConfig
	if gc.ThinkingConfig == nil || gc.ThinkingConfig.ThinkingBudget == nil || *gc.ThinkingConfig.ThinkingBudget != 512 {
		t.Fatalf("flash-lite budget should clamp to floor 512 when it fits, got %+v", gc.ThinkingConfig)
	}
}

// 控制组：flash 下限 0，预算 250 < 上限 300，原样保留。修复前后都应 PASS。
func TestR305YCFlashBudgetFitsUntouched(t *testing.T) {
	w, _ := r305ycEncode(t, "gemini-2.5-flash", 300, 250)
	r305ycAssertHeadroom(t, w, 300)
	gc := w.GenerationConfig
	if gc.ThinkingConfig == nil || gc.ThinkingConfig.ThinkingBudget == nil || *gc.ThinkingConfig.ThinkingBudget != 250 {
		t.Fatalf("flash budget 250 should pass through, got %+v", gc.ThinkingConfig)
	}
}

// 控制组：pro 预算 150 >= 下限 128 且 < 上限 200，原样保留。修复前后都应 PASS。
func TestR305YCProBudgetFitsUntouched(t *testing.T) {
	w, _ := r305ycEncode(t, "gemini-2.5-pro", 200, 150)
	r305ycAssertHeadroom(t, w, 200)
	gc := w.GenerationConfig
	if gc.ThinkingConfig == nil || gc.ThinkingConfig.ThinkingBudget == nil || *gc.ThinkingConfig.ThinkingBudget != 150 {
		t.Fatalf("pro budget 150 should pass through, got %+v", gc.ThinkingConfig)
	}
}
