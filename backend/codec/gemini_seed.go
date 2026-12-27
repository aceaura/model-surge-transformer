package codec

import (
	"fmt"
	"math"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// ResolveGeminiSeed 把 IR 的 64 位 int seed 收敛到 Gemini generationConfig.seed
// 的 int32 线宽范围 [-2147483648, 2147483647]（Bifrost toGeminiSeed 校验同一区间；
// 官方 wire 类型为 protobuf int32，超界值会被上游按 TYPE_INT32 解析失败拒为 400）。
// 代理侧选降级而非报错：夹紧到边界值保住请求，只牺牲超界部分的重现种子精确值。
// 返回值不别名调用方指针。
func ResolveGeminiSeed(seed *int) (val *int, orig int, clamped bool) {
	if seed == nil {
		return nil, 0, false
	}
	orig = *seed
	v := orig
	if v > math.MaxInt32 {
		v = math.MaxInt32
	} else if v < math.MinInt32 {
		v = math.MinInt32
	}
	return &v, orig, v != orig
}

// shapeGeminiSeedRange 为 Gemini 编码分支的 seed 夹紧补充有损诊断（编码器直接
// 调 ResolveGeminiSeed，EncodeRequest 与 EncodeRequestLossy 字节保持一致）。
func shapeGeminiSeedRange(req *ir.Request, c *noteCollector) {
	seedVal, orig, clamped := ResolveGeminiSeed(req.Seed)
	if !clamped {
		return
	}
	c.replaceLoss("seed", fmt.Sprintf(
		"model %s generationConfig.seed is a signed 32-bit integer, clamped seed %d to %d (random reproducibility outside int32 range is not preserved)",
		req.Model, orig, *seedVal))
}
