package codec

import (
	"fmt"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// GeminiMaxLogProbs 是 Gemini generationConfig.logprobs 的上限（与 OpenAI
// top_logprobs 的官方上限一致）。上游对超过 20 或负数的 logprobs 计数会返回
// 400，Bifrost convertParamsToGenerationConfig 在写回 Gemini 配置时同样把
// top_logprobs 夹紧到 20，并只在计数 > 0 时落 logprobs 字段。
const GeminiMaxLogProbs = 20

// GeminiLogProbsResolution 是 IR 的 LogProbs/TopLogProbs 在 Gemini
// responseLogprobs/logprobs 两个字段上的解析结果。除两个指针外附带的标志位
// 供 shape 阶段产出与请求体改写一一对应的诊断注记。
type GeminiLogProbsResolution struct {
	ResponseLogprobs *bool
	Logprobs         *int
	// ClampedFrom > 0 表示原 top_logprobs 超过 20 被夹紧，值为原值。
	ClampedFrom int
	// ForcedSwitchOn 表示客户端显式给了 logprobs:false，被非零 top_logprobs 覆盖为 true。
	ForcedSwitchOn bool
	// DroppedNegativeTop < 0 时存放被省略的负 top_logprobs 原值，0 表示未丢弃。
	DroppedNegativeTop int
}

// ResolveGeminiLogProbs 按 Bifrost Gemini 映射规则解析 logprobs 开关与计数：
//   - top_logprobs == nil：responseLogprobs 与 logprobs（无计数）原样沿用；
//   - top_logprobs > 0：写 logprobs=min(n, 20) 且 responseLogprobs 必须为 true——
//     Gemini 只在 responseLogprobs 为 true 时计算 logprobs，客户端同时给
//     logprobs:false 与 top_logprobs>0 时若不纠正开关，top_logprobs 会静默失效；
//   - top_logprobs == 0：与 Gemini 缺省计数 0 等价，省略 logprobs 键，开关沿用；
//   - top_logprobs < 0：上游必拒的非法计数，省略 logprobs 键保住请求，开关沿用。
//
// 返回值均为新建指针，不修改也不别名调用方的 LogProbs/TopLogProbs。
func ResolveGeminiLogProbs(logProbs *bool, topLogProbs *int) GeminiLogProbsResolution {
	var out GeminiLogProbsResolution
	if logProbs != nil {
		v := *logProbs
		out.ResponseLogprobs = &v
	}
	if topLogProbs == nil {
		return out
	}
	n := *topLogProbs
	if n < 0 {
		out.DroppedNegativeTop = n
		return out
	}
	if n == 0 {
		return out
	}
	if n > GeminiMaxLogProbs {
		out.ClampedFrom = n
		n = GeminiMaxLogProbs
	}
	out.Logprobs = &n
	on := true
	out.ResponseLogprobs = &on
	out.ForcedSwitchOn = logProbs != nil && !*logProbs
	return out
}

// shapeGeminiLogProbs 为 Gemini 编码分支的 logprobs 改写补充诊断（编码器
// 直接调 ResolveGeminiLogProbs 产出请求体，因此 EncodeRequest 与
// EncodeRequestLossy 字节保持一致）。
func shapeGeminiLogProbs(req *ir.Request, c *noteCollector) {
	res := ResolveGeminiLogProbs(req.LogProbs, req.TopLogProbs)
	if res.ClampedFrom > 0 {
		c.replaceLoss("top_logprobs", fmt.Sprintf(
			"model %s logprobs count cannot exceed %d, clamped top_logprobs %d to %d (candidates beyond %d are not returned)",
			req.Model, GeminiMaxLogProbs, res.ClampedFrom, GeminiMaxLogProbs, GeminiMaxLogProbs))
	}
	if res.ForcedSwitchOn {
		c.rewrite("logprobs", fmt.Sprintf(
			"top_logprobs %d requires log probabilities on Gemini, overrode logprobs=false to responseLogprobs=true so the requested candidates are returned",
			*req.TopLogProbs))
	}
	if res.DroppedNegativeTop < 0 {
		c.drop("top_logprobs", fmt.Sprintf(
			"model %s logprobs count must be non-negative, omitted negative top_logprobs %d so the request is not rejected",
			req.Model, res.DroppedNegativeTop))
	}
}
