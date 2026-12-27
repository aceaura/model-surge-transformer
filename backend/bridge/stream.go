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

// ErrNoEncoder 表示纯事件模式（enc == nil）下误调了 Feed / Finish。
var ErrNoEncoder = errors.New("bridge: stream has no encoder")

// Stream 一次上游流到一次客户端响应的桥。每流新建，禁止跨请求复用。
type Stream struct {
	dec           codec.StreamDecoder
	enc           codec.StreamEncoder
	finished      bool
	upstreamProto string
	clientProto   string
	// toolNameReverse 是出站请求侧工具名清洗（wire→原名）的反表：
	// 上游回的是清洗后的名字，发给客户端前还原成客户端原名。
	toolNameReverse map[string]string
}

// SetToolNameReverse 设置工具名 wire→原名 还原表（nil/空表示不还原）。
func (s *Stream) SetToolNameReverse(m map[string]string) {
	s.toolNameReverse = m
}

// SetProtocols 记录桥两端协议名，供 Health() 快照携带（可选调用）。
func (s *Stream) SetProtocols(upstreamProto, clientProto string) {
	s.upstreamProto = upstreamProto
	s.clientProto = clientProto
}

// TerminalInfo 返回上游解码器报告的终止事实；未实现可选接口时按已见错误保守返回。
func (s *Stream) TerminalInfo() ir.TerminalInfo {
	if ti, ok := s.dec.(codec.StreamTerminalInfo); ok {
		return ti.TerminalInfo()
	}
	return ir.TerminalInfo{State: ir.TerminalInProgress}
}

// Health 返回桥健康只读快照。
func (s *Stream) Health() codec.StreamHealth {
	return codec.StreamHealth{
		Terminal:         s.TerminalInfo(),
		UpstreamProtocol: s.upstreamProto,
		ClientProtocol:   s.clientProto,
		Finished:         s.finished,
	}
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
	if s.enc == nil {
		return nil, ErrNoEncoder
	}
	evs, err := s.dec.Feed(event, data)
	if err != nil {
		return nil, err
	}
	codec.RestoreToolNamesInEvents(evs, s.toolNameReverse)
	return s.encode(evs)
}

// Events 只解码不编码，供非流式聚合路径消费同一事件序列。
func (s *Stream) Events(event, data string) ([]ir.Event, error) {
	if s.finished {
		return nil, ErrClosed
	}
	evs, err := s.dec.Feed(event, data)
	if err != nil {
		return nil, err
	}
	codec.RestoreToolNamesInEvents(evs, s.toolNameReverse)
	return evs, nil
}

func (s *Stream) encode(evs []ir.Event) ([][]byte, error) {
	if s.enc == nil {
		return nil, ErrNoEncoder
	}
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
// 若解码器 Finish 交出 EvError（如 PrematureEOF）或编码已出错，
// 只保留错误终止帧，绝不再叠加 enc.Finish() 的正常收尾帧。
func (s *Stream) Finish() [][]byte {
	if s.finished {
		return nil
	}
	s.finished = true
	evs := s.dec.Finish()
	codec.RestoreToolNamesInEvents(evs, s.toolNameReverse)
	if s.enc == nil {
		return nil
	}
	frames, err := s.encode(evs)
	if err != nil || hasErrorEvent(evs) {
		return frames
	}
	return append(frames, s.enc.Finish()...)
}

func hasErrorEvent(evs []ir.Event) bool {
	for _, ev := range evs {
		if ev.Type == ir.EvError {
			return true
		}
	}
	return false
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
