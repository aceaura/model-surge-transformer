package codec

import (
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// shapeGeminiSamplingParamGate 在目标 Gemini 模型（TTS / latest Nano Banana）
// 对 temperature / topP / topK 返回 HTTP 400 时提前剥掉并报告有损注记。
func shapeGeminiSamplingParamGate(req *ir.Request, c *noteCollector) {
	if !GeminiRejectsSamplingParams(req.Model) {
		return
	}
	why := "target Gemini model rejects sampling parameter with HTTP 400 (Gemini TTS/latest Nano Banana), omitted so the request can run"
	if req.Temperature != nil {
		req.Temperature = nil
		c.drop("temperature", why)
	}
	if req.TopP != nil {
		req.TopP = nil
		c.drop("top_p", why)
	}
	if req.TopK != nil {
		req.TopK = nil
		c.drop("top_k", why)
	}
}
