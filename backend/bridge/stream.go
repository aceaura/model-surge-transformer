// Package bridge 是纯内存事件桥：上游 StreamDecoder 与客户端
// StreamEncoder 之间的有状态泵，不执行 HTTP、不决定重试。
package bridge

import (
	"errors"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// ErrClosed 表示 Finish 之后再次 Feed。Finish 幂等：重复调用返回 nil。
var ErrClosed = errors.New("bridge: stream already finished")

// Stream 一次上游流到一次客户端响应的桥。每流新建，禁止跨请求复用。
type Stream struct {
	dec      codec.StreamDecoder
	enc      codec.StreamEncoder
	finished bool
}

// New 建桥。dec/enc 必须是本次 Attempt 独立的实例。
func New(dec codec.StreamDecoder, enc codec.StreamEncoder) *Stream {
	return &Stream{dec: dec, enc: enc}
}

// Feed 接收一帧上游 SSE（event 名 + data），返回客户端帧（0 到多帧）。
func (s *Stream) Feed(event, data string) ([][]byte, error) {
	if s.finished {
		return nil, ErrClosed
	}
	evs, err := s.dec.Feed(event, data)
	if err != nil {
		return nil, err
	}
	return s.encode(evs)
}

// Events 只解码不编码，供非流式聚合路径消费同一事件序列。
func (s *Stream) Events(event, data string) ([]ir.Event, error) {
	if s.finished {
		return nil, ErrClosed
	}
	return s.dec.Feed(event, data)
}

func (s *Stream) encode(evs []ir.Event) ([][]byte, error) {
	var frames [][]byte
	for _, ev := range evs {
		fs, err := s.enc.Encode(ev)
		if err != nil {
			return frames, err
		}
		frames = append(frames, fs...)
	}
	return frames, nil
}

// Finish 冲刷上游残余事件并关闭客户端已开块、补终帧。幂等。
func (s *Stream) Finish() [][]byte {
	if s.finished {
		return nil
	}
	s.finished = true
	evs := s.dec.Finish()
	frames, err := s.encode(evs)
	if err != nil {
		// 编码失败仍要尽力关块：Finish 的关块帧不依赖内容编码成功。
		frames = append(frames, s.enc.Finish()...)
		return frames
	}
	return append(frames, s.enc.Finish()...)
}

// FinishEvents 只解码残余事件，供聚合路径收尾。幂等。
func (s *Stream) FinishEvents() []ir.Event {
	if s.finished {
		return nil
	}
	s.finished = true
	return s.dec.Finish()
}

// Heartbeat 保活帧：协议自带形状优先，否则 SSE 注释。保活不携带内容语义，
// committed 前是否写出由调用方决定。
func (s *Stream) Heartbeat() []byte {
	if hb, ok := s.enc.(codec.StreamHeartbeat); ok {
		if f := hb.HeartbeatFrame(); f != nil {
			return f
		}
	}
	return codec.HeartbeatComment
}