package codec

import "github.com/aceaura/model-surge-transformer/backend/ir"

// shapeGeminiPenaltyParamGate 在目标 Gemini 模型对 penalty / candidateCount
// 返回 400 时提前剥掉这三个参数并报有损注记，避免整请求被上游拒绝。
func shapeGeminiPenaltyParamGate(req *ir.Request, c *noteCollector) {
	if !GeminiRejectsPenaltyParams(req.Model) {
		return
	}
	if req.PresencePenalty != nil {
		req.PresencePenalty = nil
		c.drop("presence_penalty", "target Gemini model rejects presencePenalty with HTTP 400 (Gemini 3.7+/4.x/TTS), omitted so the request can run")
	}
	if req.FrequencyPenalty != nil {
		req.FrequencyPenalty = nil
		c.drop("frequency_penalty", "target Gemini model rejects frequencyPenalty with HTTP 400 (Gemini 3.7+/4.x/TTS), omitted so the request can run")
	}
	if req.Candidates != nil {
		req.Candidates = nil
		c.drop("candidate_count", "target Gemini model rejects candidateCount with HTTP 400 (Gemini 3.7+/4.x/TTS), omitted so only the default single candidate is generated")
	}
}
