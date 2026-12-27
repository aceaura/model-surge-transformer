package codec

import "github.com/aceaura/model-surge-transformer/backend/ir"

// StreamTerminalInfo 是流解码器/编码器可选实现的终止事实上报接口。
// 放在可选接口而非 StreamDecoder 主接口，避免外部自定义 codec 编译破坏。
type StreamTerminalInfo interface {
	TerminalInfo() ir.TerminalInfo
}

// StreamHealth 是一次流桥两侧健康事实的只读快照。
type StreamHealth struct {
	Terminal         ir.TerminalInfo
	UpstreamProtocol string
	ClientProtocol   string
	Finished         bool
}

// PrematureEOFError 构造上游流未达原生业务终止信号即 EOF 的统一错误。
// Kind=ErrUpstream 经 NewError 自动带 Retryable=true（committed 前换目标有意义），
// SideEffectRisk=true 提示请求已送达上游、重试可能产生第二次计费。
func PrematureEOFError() *ir.Error {
	e := ir.NewError(ir.ErrUpstream, 502, "stream_premature_eof",
		"upstream stream ended prematurely (stream_premature_eof)")
	e.SideEffectRisk = true
	return e
}
