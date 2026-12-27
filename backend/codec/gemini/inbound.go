package gemini

import (
	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// inboundCodec 是 Gemini generateContent 协议的客户端入站编解码器。
//
// 非流式响应是一份完整的 GenerateContentResponse；流式是 alt=sse 的
// data-only 帧序列，每帧一份 GenerateContentResponse，正常收尾由最后一帧
// candidates[0].finishReason 承载（Gemini 流没有 [DONE] 也没有独立结束帧）。
type inboundCodec struct{}

func (inboundCodec) Name() string { return Name }

func (inboundCodec) DecodeRequest(body []byte) (*ir.Request, error) {
	return DecodeRequest(body)
}

func (inboundCodec) NewStreamEncoder(req *ir.Request) codec.StreamEncoder {
	return newInboundStreamEncoder()
}

func (c inboundCodec) EncodeResponse(resp *ir.Response) ([]byte, error) {
	body, _, err := c.EncodeResponseLossy(resp)
	return body, err
}

func (inboundCodec) RenderError(err *ir.Error) (int, []byte) {
	return RenderError(err)
}

func (inboundCodec) RenderStreamError(err *ir.Error) [][]byte {
	return RenderStreamError(err)
}
