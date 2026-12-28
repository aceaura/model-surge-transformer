package codec_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// anthropic 响应侧上下文编辑回执（beta Message.context_management={applied_edits}）
// 的承载与跨族损耗。客户端在请求侧用 context_management.edits（clear_tool_uses /
// clear_thinking）索要裁剪，上游在推理前就地裁剪本次请求自带的历史后，于响应回填
// 实际施加的编辑明细（每条 edit 的 type 与 cleared_input_tokens / cleared_tool_uses /
// cleared_thinking_turns 计数）。非流式落在完整 Message 顶层，流式落在 message_delta
// 帧顶层（官方 BetaRawMessageDeltaEvent.context_management，不在 delta 内）。
//
// 这是 anthropic 专属回执：同族 anthropic→anthropic 必须逐字往返（非流式与流式两条
// 路径），跨族（chat_completions / responses）响应没有 context_management 槽位，整块
// 丢弃要由有损诊断报出，缺席 / 显式 null 全静默。与请求侧 context_management 透传
// 配对，构成「索要→回执」闭环。

// r446y2bEdits 是一份非空 applied_edits 回执原文（clear_tool_uses + clear_thinking）。
const r446y2bEdits = `{"applied_edits":[{"type":"clear_tool_uses_20250919","cleared_input_tokens":1200,"cleared_tool_uses":3},{"type":"clear_thinking_20251015","cleared_input_tokens":400,"cleared_thinking_turns":2}]}`

// r446y2bRespBody 拼一份带（或不带）上下文编辑回执的 anthropic 非流式响应体。
func r446y2bRespBody(cm string) string {
	tail := ""
	if cm != "" {
		tail = `,"context_management":` + cm
	}
	return `{"id":"msg_Wx9kLm2pQ7","type":"message","role":"assistant",` +
		`"model":"claude-sonnet-4-6","content":[{"type":"text","text":"ok"}],` +
		`"stop_reason":"end_turn","stop_sequence":null,` +
		`"usage":{"input_tokens":10,"output_tokens":5}` + tail + `}`
}

// r446y2bDecode 经公共出站接口把 anthropic 响应体解成中立表示。
func r446y2bDecode(t *testing.T, body string) *ir.Response {
	t.Helper()
	oc, ok := codec.Outbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("anthropic outbound missing")
	}
	resp, err := oc.DecodeResponse([]byte(body))
	if err != nil {
		t.Fatalf("DecodeResponse: %v", err)
	}
	return resp
}

// r446y2bRespNotes 取入站编码器的非流式有损说明。
func r446y2bRespNotes(t *testing.T, name string, resp *ir.Response) []string {
	t.Helper()
	ic, ok := codec.Inbound(name)
	if !ok {
		t.Fatalf("inbound %q not registered", name)
	}
	le, ok := ic.(codec.LossyResponseEncoder)
	if !ok {
		t.Fatalf("inbound %q is not a LossyResponseEncoder", name)
	}
	_, notes, err := le.EncodeResponseLossy(resp)
	if err != nil {
		t.Fatalf("%s EncodeResponseLossy: %v", name, err)
	}
	return notes
}

// r446y2bStreamNotes 取出流式编码器的 Notes()（可选出口），没实现则空。
func r446y2bStreamNotes(e codec.StreamEncoder) string {
	if sn, ok := e.(codec.StreamNotes); ok {
		return strings.Join(sn.Notes(), "; ")
	}
	return ""
}

// r446y2bFeedAnthropic 把 anthropic SSE 帧喂进流出站解码器，收齐事件。
func r446y2bFeedAnthropic(t *testing.T, frames [][2]string) []ir.Event {
	t.Helper()
	oc, ok := codec.Outbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("anthropic outbound missing")
	}
	sd := oc.NewStreamDecoder()
	var all []ir.Event
	for _, f := range frames {
		evs, err := sd.Feed(f[0], f[1])
		if err != nil {
			t.Fatalf("Feed(%s): %v", f[0], err)
		}
		all = append(all, evs...)
	}
	return append(all, sd.Finish()...)
}

// r446y2bEncodeStream 把事件序列经入站流式编码器编成 SSE 文本。
func r446y2bEncodeStream(t *testing.T, name string, events []ir.Event) string {
	t.Helper()
	ic, ok := codec.Inbound(name)
	if !ok {
		t.Fatalf("inbound %q not registered", name)
	}
	e := ic.NewStreamEncoder(nil)
	var sb strings.Builder
	for _, ev := range events {
		chunks, err := e.Encode(ev)
		if err != nil {
			t.Fatalf("%s Encode(%s): %v", name, ev.Type, err)
		}
		for _, c := range chunks {
			sb.Write(c)
		}
	}
	for _, c := range e.Finish() {
		sb.Write(c)
	}
	return sb.String()
}

// r446y2bDeltaFrames 拼一组 anthropic 流帧，message_delta 顶层带（或不带）回执。
func r446y2bDeltaFrames(cm string) [][2]string {
	delta := `{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":5}`
	if cm != "" {
		delta += `,"context_management":` + cm
	}
	delta += `}`
	return [][2]string{
		{"message_start", `{"type":"message_start","message":{"id":"msg_Wx9kLm2pQ7","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":1}}}`},
		{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`},
		{"content_block_stop", `{"type":"content_block_stop","index":0}`},
		{"message_delta", delta},
		{"message_stop", `{"type":"message_stop"}`},
	}
}

// 同族非流式往返：回执必须逐字带回（applied_edits 明细不丢）。
func TestR446Y2BSameFamilyNonStreamRoundTrip(t *testing.T) {
	resp := r446y2bDecode(t, r446y2bRespBody(r446y2bEdits))
	ic, _ := codec.Inbound(codec.ProtocolAnthropic)
	out, err := ic.EncodeResponse(resp)
	if err != nil {
		t.Fatalf("EncodeResponse: %v", err)
	}
	s := string(out)
	for _, want := range []string{"context_management", "applied_edits", "clear_tool_uses_20250919", "cleared_tool_uses", "clear_thinking_20251015", "cleared_thinking_turns"} {
		if !strings.Contains(s, want) {
			t.Errorf("同族非流式往返丢失 %q：%s", want, s)
		}
	}
	// 控制组：缺席 / 显式 null 都不该凭空写出 context_management。
	for _, cm := range []string{"", "null"} {
		resp := r446y2bDecode(t, r446y2bRespBody(cm))
		out, err := ic.EncodeResponse(resp)
		if err != nil {
			t.Fatalf("EncodeResponse control: %v", err)
		}
		if strings.Contains(string(out), "context_management") {
			t.Errorf("缺席/null 不应回写 context_management：%s", out)
		}
	}
}

// 同族流式往返：message_delta 帧顶层回执必须逐字带回。
func TestR446Y2BSameFamilyStreamRoundTrip(t *testing.T) {
	events := r446y2bFeedAnthropic(t, r446y2bDeltaFrames(r446y2bEdits))
	sse := r446y2bEncodeStream(t, codec.ProtocolAnthropic, events)
	for _, want := range []string{"context_management", "applied_edits", "clear_tool_uses_20250919", "cleared_tool_uses"} {
		if !strings.Contains(sse, want) {
			t.Errorf("同族流式往返丢失 %q：%s", want, sse)
		}
	}
	// 控制组：缺席 / 显式 null 的 message_delta 不该带 context_management。
	for _, cm := range []string{"", "null"} {
		events := r446y2bFeedAnthropic(t, r446y2bDeltaFrames(cm))
		sse := r446y2bEncodeStream(t, codec.ProtocolAnthropic, events)
		if strings.Contains(sse, "context_management") {
			t.Errorf("缺席/null 不应回写 context_management：%s", sse)
		}
	}
}

// 跨族非流式：回执整块丢弃要报出，anthropic 自家静默，缺席/null 全静默。
func TestR446Y2BCrossFamilyNonStreamNote(t *testing.T) {
	resp := r446y2bDecode(t, r446y2bRespBody(r446y2bEdits))
	foreign := []string{codec.ProtocolChatCompletions, codec.ProtocolResponses}
	for _, name := range foreign {
		notes := r446y2bRespNotes(t, name, resp)
		if !strings.Contains(strings.Join(notes, "; "), "context-management receipt") {
			t.Errorf("%s 应报 context_management 回执丢失：%v", name, notes)
		}
	}
	// anthropic 自家接得住，静默。
	if notes := r446y2bRespNotes(t, codec.ProtocolAnthropic, resp); len(notes) != 0 {
		t.Errorf("anthropic 误报：%v", notes)
	}
	// 控制组：缺席 / 显式 null 全静默。
	for _, cm := range []string{"", "null"} {
		resp := r446y2bDecode(t, r446y2bRespBody(cm))
		for _, name := range append([]string{codec.ProtocolAnthropic}, foreign...) {
			if notes := r446y2bRespNotes(t, name, resp); len(notes) != 0 {
				t.Errorf("%s 缺席/null 误报：%v", name, notes)
			}
		}
	}
}

// 跨族流式：回执随收尾帧抵达，丢弃要报出，anthropic 自家静默，缺席/null 全静默。
func TestR446Y2BCrossFamilyStreamNote(t *testing.T) {
	resp := r446y2bDecode(t, r446y2bRespBody(r446y2bEdits))
	foreign := []string{codec.ProtocolChatCompletions, codec.ProtocolResponses}
	for _, name := range foreign {
		ic, _ := codec.Inbound(name)
		e := ic.NewStreamEncoder(nil)
		for _, ev := range ir.ResponseEvents(resp) {
			if _, err := e.Encode(ev); err != nil {
				t.Fatalf("%s Encode: %v", name, err)
			}
		}
		e.Finish()
		if got := r446y2bStreamNotes(e); !strings.Contains(got, "context-management receipt") {
			t.Errorf("%s 流式应报 context_management 回执丢失：%q", name, got)
		}
	}
	// anthropic 自家 encoder 不报。
	ic, _ := codec.Inbound(codec.ProtocolAnthropic)
	e := ic.NewStreamEncoder(nil)
	for _, ev := range ir.ResponseEvents(resp) {
		e.Encode(ev)
	}
	e.Finish()
	if got := r446y2bStreamNotes(e); got != "" {
		t.Errorf("anthropic 流式误报：%q", got)
	}
	// 控制组：缺席 / 显式 null 全静默。
	for _, cm := range []string{"", "null"} {
		resp := r446y2bDecode(t, r446y2bRespBody(cm))
		for _, name := range foreign {
			ic, _ := codec.Inbound(name)
			e := ic.NewStreamEncoder(nil)
			for _, ev := range ir.ResponseEvents(resp) {
				e.Encode(ev)
			}
			e.Finish()
			if got := r446y2bStreamNotes(e); strings.Contains(got, "context-management receipt") {
				t.Errorf("%s 缺席/null 流式误报：%q", name, got)
			}
		}
	}
}
