package codec_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/bridge"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// prematureCutFixtures 是四上游「只有业务片段、没有任何原生业务终止信号」的断流。
// Anthropic 只到 content_block_delta（无 stop_reason / message_stop）；
// Chat 只有 content 分片（无 finish_reason / [DONE]）；
// Responses 只有 output_text.delta（无 response.completed/incomplete/failed）；
// Gemini 只有 text 分片（无 finishReason / promptFeedback.blockReason）。
func prematureCutFixtures() map[string]string {
	return map[string]string{
		codec.ProtocolAnthropic: strings.Join([]string{
			`event: message_start`,
			`data: {"type":"message_start","message":{"id":"msg_cut","model":"m","role":"assistant","usage":{"input_tokens":9}}}`,
			``,
			`event: content_block_start`,
			`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			``,
			`event: content_block_delta`,
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial answer"}}`,
			``,
		}, "\n"),
		codec.ProtocolChatCompletions: strings.Join([]string{
			`data: {"id":"chat_cut","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"role":"assistant"}}]}`,
			``,
			`data: {"id":"chat_cut","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"content":"partial answer"}}]}`,
			``,
		}, "\n"),
		codec.ProtocolResponses: strings.Join([]string{
			`event: response.created`,
			`data: {"type":"response.created","sequence_number":0,"response":{"id":"resp_cut","object":"response","model":"m","status":"in_progress"}}`,
			``,
			`event: response.output_text.delta`,
			`data: {"type":"response.output_text.delta","sequence_number":1,"output_index":0,"content_index":0,"item_id":"msg_1","delta":"partial answer"}`,
			``,
		}, "\n"),
		codec.ProtocolGemini: strings.Join([]string{
			`data: {"responseId":"gem_cut","modelVersion":"m","candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"partial answer"}]}}]}`,
			``,
		}, "\n"),
	}
}

// TestPrematureEOFNeverFabricatesSuccess 覆盖 F-07 验收：四上游无业务终止断流 ×
// 四客户端编码。上游侧必须恰好一个 EvError(code=stream_premature_eof)、进入
// irHalted 后不再产出事件且 TerminalInfo 报 PrematureEOF；客户端线上必须收到
// 原生错误终态帧且绝不出现伪造的正常收尾标志。
func TestPrematureEOFNeverFabricatesSuccess(t *testing.T) {
	cuts := prematureCutFixtures()
	for _, up := range codec.OutboundNames() {
		raw, ok := cuts[up]
		if !ok {
			t.Fatalf("缺少上游 %s 的断流 fixture", up)
		}
		upCodec, _ := codec.Outbound(up)
		dec := upCodec.NewStreamDecoder()
		ti, ok := dec.(codec.StreamTerminalInfo)
		if !ok {
			t.Fatalf("%s 解码器未实现 StreamTerminalInfo", up)
		}

		var irEvents []ir.Event
		sc := codec.NewFrameScanner(strings.NewReader(raw))
		for sc.Scan() {
			f := sc.Frame()
			evs, err := dec.Feed(f.Event, f.Data)
			if err != nil {
				t.Fatalf("%s Feed: %v", up, err)
			}
			irEvents = append(irEvents, evs...)
		}
		fin := dec.Finish()
		var errs []*ir.Error
		for _, ev := range fin {
			if ev.Type == ir.EvError {
				errs = append(errs, ev.Err)
			}
		}
		if len(errs) != 1 || errs[0] == nil || errs[0].Code != "stream_premature_eof" {
			t.Fatalf("%s Finish 应恰好给一个 stream_premature_eof EvError，实得 %+v", up, fin)
		}
		irEvents = append(irEvents, fin...)

		// irHalted 锁：错误终态后迟到业务帧与重复 Finish 都不得再产出事件。
		again, err := dec.Feed("data", `{"choices":[{"delta":{"content":"late"},"finish_reason":"stop"}]}`)
		if err != nil || len(again) != 0 {
			t.Fatalf("%s 终态锁后 Feed 仍产出: %v %v", up, again, err)
		}
		if more := dec.Finish(); len(more) != 0 {
			t.Fatalf("%s 重复 Finish 仍产出: %v", up, more)
		}
		info := ti.TerminalInfo()
		if !info.PrematureEOF() || !info.SawErrorEvent || info.SawTerminalSignal || info.NormalForClient() {
			t.Fatalf("%s TerminalInfo = %+v，want PrematureEOF 且 SawErrorEvent", up, info)
		}
		// 上游 IR 事件序列里绝不存在伪造的 EvMessageStop / 非空正常 stop_reason。
		for _, ev := range irEvents {
			if ev.Type == ir.EvMessageStop {
				t.Fatalf("%s 断流产出了 EvMessageStop", up)
			}
			if ev.Type == ir.EvMessageDelta && ev.StopReason != "" {
				t.Fatalf("%s 断流产出了 stop_reason=%s", up, ev.StopReason)
			}
		}

		for _, client := range codec.InboundNames() {
			t.Run(up+"→"+client, func(t *testing.T) {
				ci, _ := codec.Inbound(client)
				enc := ci.NewStreamEncoder(nil)
				b := bridge.New(upCodec.NewStreamDecoder(), enc)
				b.SetProtocols(up, client)
				var wire strings.Builder
				sc := codec.NewFrameScanner(strings.NewReader(raw))
				for sc.Scan() {
					f := sc.Frame()
					fs, err := b.Feed(f.Event, f.Data)
					if err != nil {
						t.Fatalf("bridge Feed: %v", err)
					}
					for _, fr := range fs {
						wire.Write(fr)
					}
				}
				for _, fr := range b.Finish() {
					wire.Write(fr)
				}
				s := wire.String()
				if h := b.Health(); !h.Terminal.PrematureEOF() || !h.Finished {
					t.Fatalf("bridge Health = %+v，want Finished + PrematureEOF", h)
				}
				switch client {
				case codec.ProtocolAnthropic:
					if !strings.Contains(s, "event: error") || !strings.Contains(s, `"type":"api_error"`) {
						t.Fatalf("Anthropic 客户端未收到 api_error error 帧:\n%s", s)
					}
					if strings.Contains(s, "message_stop") {
						t.Fatalf("Anthropic 客户端收到伪造 message_stop:\n%s", s)
					}
				case codec.ProtocolChatCompletions:
					if !strings.Contains(s, `"code":"stream_premature_eof"`) {
						t.Fatalf("Chat 客户端未收到 stream_premature_eof 错误帧:\n%s", s)
					}
					if strings.Contains(s, "[DONE]") || strings.Contains(s, `"finish_reason"`) {
						t.Fatalf("Chat 错误流混入 [DONE] 或 finish_reason:\n%s", s)
					}
				case codec.ProtocolResponses:
					if strings.Count(s, "response.failed") == 0 || !strings.Contains(s, `"code":"server_error"`) {
						t.Fatalf("Responses 客户端未收到 response.failed(server_error):\n%s", s)
					}
					if strings.Contains(s, "response.completed") || strings.Contains(s, "response.incomplete") {
						t.Fatalf("Responses 客户端收到伪造 completed/incomplete:\n%s", s)
					}
				case codec.ProtocolGemini:
					if !strings.Contains(s, `"error"`) {
						t.Fatalf("Gemini 客户端未收到 error 帧:\n%s", s)
					}
					if strings.Contains(s, `"finishReason"`) {
						t.Fatalf("Gemini 客户端收到伪造 finishReason:\n%s", s)
					}
				}
			})
		}
	}
}

// TestConfirmedBusinessStopSurvivesMissingTransportTail 验证 F-07 另一侧：
// 原生业务终止信号已到达、仅缺传输层收尾帧时仍按真实业务原因正常收尾，不误判断流。
func TestConfirmedBusinessStopSurvivesMissingTransportTail(t *testing.T) {
	cases := map[string]struct {
		raw      string
		wantStop ir.StopReason
	}{
		codec.ProtocolAnthropic: {
			raw: strings.Join([]string{
				`event: message_start`,
				`data: {"type":"message_start","message":{"id":"m1","model":"m","role":"assistant"}}`,
				``,
				`event: message_delta`,
				`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}`,
				``,
			}, "\n"),
			wantStop: ir.StopEndTurn,
		},
		codec.ProtocolChatCompletions: {
			raw:      `data: {"id":"c1","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n",
			wantStop: ir.StopEndTurn,
		},
		codec.ProtocolResponses: {
			raw: `event: response.incomplete` + "\n" +
				`data: {"type":"response.incomplete","sequence_number":1,"response":{"id":"r1","object":"response","model":"m","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"}}}` + "\n\n",
			wantStop: ir.StopMaxTokens,
		},
		codec.ProtocolGemini: {
			raw: `data: {"candidates":[{"index":0,"content":{"role":"model","parts":[{"functionCall":{"name":"f","args":{"x":1}}}]}}]}` + "\n\n" +
				`data: {"candidates":[{"index":0,"finishReason":"STOP"}]}` + "\n\n",
			wantStop: ir.StopToolUse,
		},
	}
	for proto, tc := range cases {
		t.Run(proto, func(t *testing.T) {
			c, _ := codec.Outbound(proto)
			dec := c.NewStreamDecoder()
			var all []ir.Event
			sc := codec.NewFrameScanner(strings.NewReader(tc.raw))
			for sc.Scan() {
				f := sc.Frame()
				evs, err := dec.Feed(f.Event, f.Data)
				if err != nil {
					t.Fatalf("Feed: %v", err)
				}
				all = append(all, evs...)
			}
			all = append(all, dec.Finish()...)
			var stop ir.StopReason
			var sawMsgStop, sawErr bool
			for _, ev := range all {
				if ev.Type == ir.EvMessageDelta && ev.StopReason != "" {
					stop = ev.StopReason
				}
				if ev.Type == ir.EvMessageStop {
					sawMsgStop = true
				}
				if ev.Type == ir.EvError {
					sawErr = true
				}
			}
			if sawErr || !sawMsgStop || stop != tc.wantStop {
				t.Fatalf("得 stop=%q msgStop=%v err=%v，want stop=%q 正常完成", stop, sawMsgStop, sawErr, tc.wantStop)
			}
			if ti := dec.(codec.StreamTerminalInfo).TerminalInfo(); ti.PrematureEOF() || !ti.NormalForClient() {
				t.Fatalf("TerminalInfo = %+v，不应判为 PrematureEOF", ti)
			}
		})
	}
}
