package codec_test

import (
	"bytes"
	"net/http"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/codec/schemadialect"
)

// Fuzz 门禁（设计文档 §13.6）：崩溃、无限循环、非法输出都是失败。
// 错误返回是合法结果；panic 不是。

func FuzzDecodeRequest(f *testing.F) {
	f.Add([]byte(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"messages":[{"role":"user","content":[{"type":"text","text":"x"}]}],"max_tokens":1}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		for _, name := range codec.InboundNames() {
			c, _ := codec.Inbound(name)
			_, _ = c.DecodeRequest(data)
		}
	})
}

func FuzzDecodeResponse(f *testing.F) {
	f.Add([]byte(`{"id":"x","content":[{"type":"text","text":"hi"}],"stop_reason":"end_turn"}`))
	f.Add([]byte(`{}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		for _, name := range codec.OutboundNames() {
			c, _ := codec.Outbound(name)
			_, _ = c.DecodeResponse(data)
		}
	})
}

func FuzzDecodeError(f *testing.F) {
	f.Add([]byte(`{"error":{"message":"rate limited","type":"rate_limit_error"}}`))
	f.Add([]byte(`not json`))
	f.Fuzz(func(t *testing.T, data []byte) {
		h := http.Header{"Retry-After": []string{"1"}}
		for _, name := range codec.OutboundNames() {
			c, _ := codec.Outbound(name)
			_ = c.DecodeError(429, h, data)
		}
	})
}

func FuzzSSEScanner(f *testing.F) {
	f.Add([]byte("event: message\ndata: {}\n\n"))
	f.Add([]byte(": keepalive\n\ndata: a\ndata: b\n\n"))
	f.Add([]byte("data: [DONE]\n\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		sc := codec.NewFrameScanner(bytes.NewReader(data))
		for i := 0; sc.Scan() && i < 100000; i++ {
			_ = sc.Frame()
		}
		_ = sc.Err()
	})
}

func FuzzStreamFeed(f *testing.F) {
	f.Add([]byte(`{"type":"content_block_delta","delta":{"type":"text_delta","text":"hi"}}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(`null`))
	f.Fuzz(func(t *testing.T, data []byte) {
		for _, name := range codec.OutboundNames() {
			c, _ := codec.Outbound(name)
			dec := c.NewStreamDecoder()
			_, _ = dec.Feed("message", string(data))
			_, _ = dec.Feed("", string(data))
			_ = dec.Finish()
		}
	})
}

func FuzzSchemaNormalize(f *testing.F) {
	f.Add([]byte(`{"type":"object","properties":{"a":{"type":["string","null"]}}}`))
	f.Add([]byte(`{"type":"object","additionalProperties":false,"minLength":3}`))
	f.Add([]byte(`{bad json`))
	f.Fuzz(func(t *testing.T, data []byte) {
		for _, name := range codec.OutboundNames() {
			c, _ := codec.Outbound(name)
			_, _ = schemadialect.Normalize(data, c.Caps().SchemaDialect)
		}
	})
}