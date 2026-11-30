package bridge_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/bridge"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// upstreamFrames 用 anthropic 入站编码器把 IR 事件编成合法上游 SSE 帧串。
func upstreamFrames(t *testing.T, evs []ir.Event) []byte {
	t.Helper()
	ic, ok := codec.Inbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("anthropic inbound not registered")
	}
	enc := ic.NewStreamEncoder(nil)
	var buf bytes.Buffer
	for _, ev := range evs {
		fs, err := enc.Encode(ev)
		if err != nil {
			t.Fatalf("encode event: %v", err)
		}
		for _, f := range fs {
			buf.Write(f)
		}
	}
	for _, f := range enc.Finish() {
		buf.Write(f)
	}
	return buf.Bytes()
}

func sampleEvents() []ir.Event {
	resp := &ir.Response{
		ID:    "msg_bridge",
		Model: "claude-test",
		Content: []ir.Block{
			{Type: ir.BlockText, Text: "hello bridge"},
		},
		StopReason: ir.StopEndTurn,
	}
	return ir.ResponseEvents(resp)
}

func runBridge(t *testing.T, feed func(s *bridge.Stream, ev, data string) ([][]byte, error), raw []byte) [][]byte {
	t.Helper()
	oc, _ := codec.Outbound(codec.ProtocolAnthropic)
	ic, _ := codec.Inbound(codec.ProtocolChatCompletions)
	s := bridge.New(oc.NewStreamDecoder(), ic.NewStreamEncoder(nil))
	var out [][]byte
	sc := codec.NewFrameScanner(bytes.NewReader(raw))
	for sc.Scan() {
		f := sc.Frame()
		fs, err := feed(s, f.Event, f.Data)
		if err != nil {
			t.Fatalf("feed: %v", err)
		}
		out = append(out, fs...)
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scanner: %v", err)
	}
	return append(out, s.Finish()...)
}

func TestFragmentEquivalence(t *testing.T) {
	raw := upstreamFrames(t, sampleEvents())
	whole := runBridge(t, (*bridge.Stream).Feed, raw)

	// 逐字节切分后再组帧：与整帧 Feed 的客户端输出必须等价。
	oc, _ := codec.Outbound(codec.ProtocolAnthropic)
	ic, _ := codec.Inbound(codec.ProtocolChatCompletions)
	s := bridge.New(oc.NewStreamDecoder(), ic.NewStreamEncoder(nil))
	var byteOut [][]byte
	var pending bytes.Buffer
	flush := func() {
		sc := codec.NewFrameScanner(bytes.NewReader(pending.Bytes()))
		for sc.Scan() {
			f := sc.Frame()
			fs, err := s.Feed(f.Event, f.Data)
			if err != nil {
				t.Fatalf("byte feed: %v", err)
			}
			byteOut = append(byteOut, fs...)
		}
		pending.Reset()
	}
	for i := 0; i < len(raw); i++ {
		pending.WriteByte(raw[i])
		if raw[i] == '\n' {
			flush()
		}
	}
	flush()
	byteOut = append(byteOut, s.Finish()...)

	if len(whole) != len(byteOut) {
		t.Fatalf("frame count differs: whole=%d byte=%d", len(whole), len(byteOut))
	}
	for i := range whole {
		if !bytes.Equal(whole[i], byteOut[i]) {
			t.Fatalf("frame %d differs:\nwhole=%s\nbyte=%s", i, whole[i], byteOut[i])
		}
	}
}

func TestFinishIdempotentAndClosedFeed(t *testing.T) {
	oc, _ := codec.Outbound(codec.ProtocolAnthropic)
	ic, _ := codec.Inbound(codec.ProtocolChatCompletions)
	s := bridge.New(oc.NewStreamDecoder(), ic.NewStreamEncoder(nil))
	first := s.Finish()
	if second := s.Finish(); second != nil {
		t.Fatalf("second Finish must be nil, got %d frames", len(second))
	}
	if len(first) == 0 {
		t.Fatal("Finish must emit client terminal frames")
	}
	if _, err := s.Feed("", "{}"); err != bridge.ErrClosed {
		t.Fatalf("feed after finish: want ErrClosed, got %v", err)
	}
}

func TestAggregateMatchesStreamText(t *testing.T) {
	raw := upstreamFrames(t, sampleEvents())
	oc, _ := codec.Outbound(codec.ProtocolAnthropic)
	s := bridge.New(oc.NewStreamDecoder(), nil)
	var a bridge.Aggregate
	sc := codec.NewFrameScanner(bytes.NewReader(raw))
	for sc.Scan() {
		f := sc.Frame()
		evs, err := s.Events(f.Event, f.Data)
		if err != nil {
			t.Fatalf("events: %v", err)
		}
		a.AddAll(evs)
	}
	a.AddAll(s.FinishEvents())
	if ov := a.Overflow(); ov != "" {
		t.Fatalf("unexpected overflow: %s", ov)
	}
	resp := a.Response()
	var text strings.Builder
	for _, b := range resp.Content {
		if b.Type == ir.BlockText {
			text.WriteString(b.Text)
		}
	}
	if text.String() != "hello bridge" {
		t.Fatalf("aggregate text = %q", text.String())
	}
	if resp.StopReason != ir.StopEndTurn {
		t.Fatalf("stop reason = %v", resp.StopReason)
	}
}

func TestHeartbeatFallback(t *testing.T) {
	oc, _ := codec.Outbound(codec.ProtocolAnthropic)
	ic, _ := codec.Inbound(codec.ProtocolChatCompletions)
	s := bridge.New(oc.NewStreamDecoder(), ic.NewStreamEncoder(nil))
	if hb := s.Heartbeat(); len(hb) == 0 {
		t.Fatal("heartbeat must not be empty")
	}
}