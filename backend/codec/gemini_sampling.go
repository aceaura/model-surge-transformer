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

// shapeGeminiIgnoredSamplingGate 把上游会静默忽略的采样参数转为显式剥离 + 有损注记，
// 避免客户端误以为自定义采样生效（Strict 模式下如实拒绝）。排在 400 拒绝门控之后。
func shapeGeminiIgnoredSamplingGate(req *ir.Request, c *noteCollector) {
	if !GeminiIgnoresSamplingParams(req.Model) {
		return
	}
	why := "target Gemini model ignores custom token sampling parameters (upstream silently ignores temperature/topP/topK), omitted and reported so the caller knows sampling has no effect"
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
