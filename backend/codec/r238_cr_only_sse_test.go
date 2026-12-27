package codec_test

import (
	"io"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/bridge"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
)

// r236zBOneByteReader 每次 Read 只返回 1 字节，强制把 CR 与随后的 LF 拆到不同网络分片。
type r236zBOneByteReader struct{ s string }

func (r *r236zBOneByteReader) Read(p []byte) (int, error) {
	if r.s == "" {
		return 0, io.EOF
	}
	p[0] = r.s[0]
	r.s = r.s[1:]
	return 1, nil
}

func TestR236ZBFrameScannerBareCRLineEndings(t *testing.T) {
	input := ": keep-alive\r" +
		"event: message_start\rdata: {\"type\":\rdata: \"message_start\"}\r\r" +
		"\r" +
		"data: line1\rdata:  two-spaces\r\r" +
		"event: response.completed\rdata: {\"a\":2}\r" // EOF 半帧也应交出
	sc := codec.NewFrameScanner(strings.NewReader(input))
	var got []codec.Frame
	for sc.Scan() {
		got = append(got, sc.Frame())
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("Err() = %v, want nil", err)
	}
	if len(got) != 3 {
		t.Fatalf("frames = %#v, want 3 frames", got)
	}
	if got[0].Event != "message_start" || got[0].Data != "{\"type\":\n\"message_start\"}" {
		t.Errorf("frame 0 = %#v", got[0])
	}
	if got[1].Event != "" || got[1].Data != "line1\n two-spaces" {
		t.Errorf("frame 1 = %#v", got[1])
	}
	if got[2].Event != "response.completed" || got[2].Data != `{"a":2}` {
		t.Errorf("frame 2 = %#v", got[2])
	}
}

func TestR236ZBBridgeChatStreamBareCRWithSplitCRLF(t *testing.T) {
	// 前半段用裸 CR 行尾，后半段用 CRLF 且把 \r 与 \n 拆到不同 Read 调用。
	input := ": ping\r\r" +
		`data: {"id":"chatcmpl_r236zb","object":"chat.completion.chunk","created":1700000001,"model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant","content":"Hello"},"finish_reason":null}]}` + "\r" +
		`data: {"id":"chatcmpl_r236zb","object":"chat.completion.chunk","created":1700000001,"model":"gpt-4o","choices":[{"index":0,"delta":{"content":" world"},"finish_reason":null}]}` + "\r\n\r\n" +
		`data: {"id":"chatcmpl_r236zb","object":"chat.completion.chunk","created":1700000001,"model":"gpt-4o","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\r\n\r\n" +
		"data: [DONE]\r\n\r\n"

	oc, _ := codec.Outbound("chat_completions")
	ic, _ := codec.Inbound("chat_completions")
	s := bridge.New(oc.NewStreamDecoder(), ic.NewStreamEncoder(nil))
	sc := codec.NewFrameScanner(&r236zBOneByteReader{s: input})
	var out strings.Builder
	for sc.Scan() {
		f := sc.Frame()
		fs, err := s.Feed(f.Event, f.Data)
		if err != nil {
			t.Fatalf("bridge Feed error: %v", err)
		}
		for _, fr := range fs {
			out.Write(fr)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("FrameScanner Err = %v", err)
	}
	for _, fr := range s.Finish() {
		out.Write(fr)
	}
	res := out.String()
	if !strings.Contains(res, "Hello") || !strings.Contains(res, " world") || !strings.Contains(res, `"stop"`) || strings.Contains(res, "stream_premature_eof") {
		t.Fatalf("unexpected client SSE output: %s", res)
	}
}

func TestR236ZBFrameScannerLFAndCRLFControl(t *testing.T) {
	input := "\r\n" +
		": comment\r\n" +
		"event: tick\n" +
		"data: first\n" +
		"data: second\r\n" +
		"\n" +
		"data: {\"ok\":true}\r\n\r\n"
	sc := codec.NewFrameScanner(strings.NewReader(input))
	var got []codec.Frame
	for sc.Scan() {
		got = append(got, sc.Frame())
	}
	if err := sc.Err(); err != nil || len(got) != 2 {
		t.Fatalf("got=%#v err=%v", got, err)
	}
	if got[0].Event != "tick" || got[0].Data != "first\nsecond" || got[1].Data != `{"ok":true}` {
		t.Fatalf("unexpected frames: %#v", got)
	}
}
