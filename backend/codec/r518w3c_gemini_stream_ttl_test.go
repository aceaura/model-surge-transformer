// Placement: backend/codec/r518w3c_gemini_stream_ttl_test.go (package codec_test).
//
// 车道 C（IR→gemini 流式响应编码注记完备性，规则 b 分叉）：anthropic 上游缓存写入
// TTL 细分（cache_creation.ephemeral_5m/1h_input_tokens，IR Usage.CacheWriteDetailsKnown）
// 投给 gemini 客户端时，usageMetadata 没有 5m/1h 槽位，细分丢弃、写入总量并进
// promptTokenCount 保留。非流式 EncodeResponseLossy 早已按 DescribeResponseCacheDetailsLoss
// → CacheCreationDetailsDropNote 报出；gemini 流式编码器 Notes() 此前零 TTL 注记
// （mergeMetaEvents 合并用量处未置 droppedCacheDetails 标记）。chat/responses 流式
// 早已照 lossy.go 设计契约置位报出。本测试钉住补齐后的 gemini 流式注记：与非流式
// 同判据（CacheWriteDetailsKnown）、同措辞（CacheCreationDetailsDropNote），wire 形状
// 零改动（note-only）。控制组：明细未知（无 cache_creation 对象）不报 TTL；
// chat/responses 流式对称不受影响；跨帧去重报一次。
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

// w3cTTLResp 构造带缓存写入 TTL 明细的 anthropic 源响应（明细已知）。
func w3cTTLResp() *ir.Response {
	return &ir.Response{
		ID: "msg_01TTLw3cXk9Lm2pQr", Model: "claude-sonnet-4-5", StopReason: ir.StopEndTurn,
		Content: []ir.Block{{Type: ir.BlockText, Text: "hello"}},
		Usage: ir.Usage{
			InputTokens: 10, OutputTokens: 5,
			CacheWriteTokens: 100, CacheWrite5mTokens: 80, CacheWrite1hTokens: 20,
			CacheWriteDetailsKnown: true,
		},
	}
}

// w3cStreamNotes 把整份响应投影成事件流喂给 target 流式编码器，收 Notes()。
func w3cStreamNotes(t *testing.T, target string, resp *ir.Response) []string {
	t.Helper()
	ic, ok := codec.Inbound(target)
	if !ok {
		t.Fatalf("%s inbound missing", target)
	}
	enc := ic.NewStreamEncoder(nil)
	for _, ev := range ir.ResponseEvents(resp) {
		if _, err := enc.Encode(ev); err != nil {
			t.Fatalf("%s stream Encode(%s): %v", target, ev.Type, err)
		}
	}
	enc.Finish()
	if sn, ok := enc.(codec.StreamNotes); ok {
		return sn.Notes()
	}
	return nil
}

// w3cStreamNotesEvents 直接把事件序列喂给 target 流式编码器（真流式路径用）。
func w3cStreamNotesEvents(t *testing.T, target string, evs []ir.Event) []string {
	t.Helper()
	ic, ok := codec.Inbound(target)
	if !ok {
		t.Fatalf("%s inbound missing", target)
	}
	enc := ic.NewStreamEncoder(nil)
	for _, ev := range evs {
		if _, err := enc.Encode(ev); err != nil {
			t.Fatalf("%s stream Encode(%s): %v", target, ev.Type, err)
		}
	}
	enc.Finish()
	if sn, ok := enc.(codec.StreamNotes); ok {
		return sn.Notes()
	}
	return nil
}

func w3cHasTTL(notes []string) bool {
	for _, n := range notes {
		if strings.Contains(n, "cache-creation TTL details") {
			return true
		}
	}
	return false
}

func w3cCountTTL(notes []string) int {
	n := 0
	for _, s := range notes {
		if strings.Contains(s, "cache-creation TTL details") {
			n++
		}
	}
	return n
}

// 核心：gemini 流式（整份投影路径）须报 TTL 明细丢失，措辞与非流式共用构造器。
func TestR518W3CGeminiStreamProjectionTTLNoted(t *testing.T) {
	notes := w3cStreamNotes(t, "gemini", w3cTTLResp())
	if !w3cHasTTL(notes) {
		t.Fatalf("gemini stream TTL details silent (rule b gap): notes=%v, want %q", notes, codec.CacheCreationDetailsDropNote())
	}
}

// 核心：gemini 流式（真流式路径，usage 随 message_start 抵达）同样须报。
func TestR518W3CGeminiStreamTrueSSETTLNoted(t *testing.T) {
	oc, ok := codec.Outbound("anthropic")
	if !ok {
		t.Fatal("anthropic outbound missing")
	}
	sd := oc.NewStreamDecoder()
	frames := [][2]string{
		{"message_start", `{"type":"message_start","message":{"id":"msg_01TTLw3cXk9Lm2pQr","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":0,"cache_creation_input_tokens":100,"cache_read_input_tokens":0,"cache_creation":{"ephemeral_5m_input_tokens":80,"ephemeral_1h_input_tokens":20}}}}`},
		{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello"}}`},
		{"content_block_stop", `{"type":"content_block_stop","index":0}`},
		{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":5}}`},
		{"message_stop", `{"type":"message_stop"}`},
	}
	var evs []ir.Event
	for _, f := range frames {
		out, err := sd.Feed(f[0], f[1])
		if err != nil {
			t.Fatalf("anthropic Feed(%s): %v", f[0], err)
		}
		evs = append(evs, out...)
	}
	evs = append(evs, sd.Finish()...)
	notes := w3cStreamNotesEvents(t, "gemini", evs)
	if !w3cHasTTL(notes) {
		t.Fatalf("gemini true-stream TTL details silent (rule b gap): notes=%v, want %q", notes, codec.CacheCreationDetailsDropNote())
	}
}

// 核心：规则 b 对称——gemini 非流式与流式 TTL 注记同措辞。
func TestR518W3CGeminiStreamNonStreamParity(t *testing.T) {
	resp := w3cTTLResp()
	ic, _ := codec.Inbound("gemini")
	lre := ic.(codec.LossyResponseEncoder)
	_, nsNotes, err := lre.EncodeResponseLossy(resp)
	if err != nil {
		t.Fatalf("gemini non-stream encode: %v", err)
	}
	sNotes := w3cStreamNotes(t, "gemini", resp)
	want := codec.CacheCreationDetailsDropNote()
	nsHas, sHas := false, false
	for _, n := range nsNotes {
		if n == want {
			nsHas = true
		}
	}
	for _, n := range sNotes {
		if n == want {
			sHas = true
		}
	}
	if !nsHas || !sHas {
		t.Fatalf("rule b parity broken: non-stream has=%v stream has=%v (both want %q); ns=%v s=%v", nsHas, sHas, want, nsNotes, sNotes)
	}
}

// 核心：明细已知为零（cache_creation 对象存在但两档皆 0）仍须报——
// CacheWriteDetailsKnown 区分「明细确实是零」与「上游没给明细」。
func TestR518W3CKnownZeroDetailsStillNoted(t *testing.T) {
	resp := w3cTTLResp()
	resp.Usage.CacheWriteTokens = 0
	resp.Usage.CacheWrite5mTokens = 0
	resp.Usage.CacheWrite1hTokens = 0
	resp.Usage.CacheWriteDetailsKnown = true
	notes := w3cStreamNotes(t, "gemini", resp)
	if !w3cHasTTL(notes) {
		t.Fatalf("known-zero TTL details silent: notes=%v, want %q", notes, codec.CacheCreationDetailsDropNote())
	}
}

// 核心：跨帧去重——多帧携带明细已知用量，TTL 注记只报一次。
func TestR518W3CTTLDedupAcrossFrames(t *testing.T) {
	u := ir.Usage{InputTokens: 10, CacheWriteTokens: 100, CacheWrite5mTokens: 80, CacheWrite1hTokens: 20, CacheWriteDetailsKnown: true}
	evs := []ir.Event{
		{Type: ir.EvMessageStart, MessageID: "msg_01TTLw3cXk9Lm2pQr", Model: "claude-sonnet-4-5", Usage: &u},
		{Type: ir.EvMessageDelta, StopReason: ir.StopEndTurn, Usage: &u},
		{Type: ir.EvMessageStop},
	}
	notes := w3cStreamNotesEvents(t, "gemini", evs)
	if n := w3cCountTTL(notes); n != 1 {
		t.Fatalf("TTL note count=%d, want 1 (cross-frame dedup): notes=%v", n, notes)
	}
}

// 控制：note-only——wire 形状零改动。终止帧 usageMetadata 不含 TTL 槽位，
// 写入总量并进 promptTokenCount 保住聚合（input10+write100=110）。
func TestR518W3CControlWireUnchanged(t *testing.T) {
	ic, _ := codec.Inbound("gemini")
	enc := ic.NewStreamEncoder(nil)
	var frames [][]byte
	for _, ev := range ir.ResponseEvents(w3cTTLResp()) {
		out, err := enc.Encode(ev)
		if err != nil {
			t.Fatalf("Encode: %v", err)
		}
		frames = append(frames, out...)
	}
	frames = append(frames, enc.Finish()...)
	var terminal string
	for _, f := range frames {
		s := string(f)
		if strings.Contains(s, "usageMetadata") {
			terminal = s
		}
		if strings.Contains(s, "ephemeral") || strings.Contains(s, "5m") || strings.Contains(s, "1h") {
			t.Fatalf("TTL detail leaked into gemini wire: %s", s)
		}
	}
	if terminal == "" {
		t.Fatal("no usageMetadata frame found")
	}
	if !strings.Contains(terminal, `"promptTokenCount":110`) {
		t.Fatalf("aggregate input total not preserved (want promptTokenCount:110): %s", terminal)
	}
}

// 控制：明细未知（cache_creation_input_tokens>0 但无 cache_creation 对象）→
// CacheWriteDetailsKnown=false → 不报 TTL（cache write tokens 归因维度另报）。
func TestR518W3CControlNoBreakdownSilent(t *testing.T) {
	resp := w3cTTLResp()
	resp.Usage.CacheWrite5mTokens = 0
	resp.Usage.CacheWrite1hTokens = 0
	resp.Usage.CacheWriteDetailsKnown = false
	notes := w3cStreamNotes(t, "gemini", resp)
	if w3cHasTTL(notes) {
		t.Fatalf("TTL note fired without known details (false positive): notes=%v", notes)
	}
}

// 控制：chat/responses 流式 TTL 注记对称不受本补丁影响。
func TestR518W3CControlChatResponsesSymmetric(t *testing.T) {
	for _, target := range []string{"chat_completions", "responses"} {
		notes := w3cStreamNotes(t, target, w3cTTLResp())
		if !w3cHasTTL(notes) {
			t.Fatalf("%s stream TTL note missing (control regression): notes=%v", target, notes)
		}
	}
}
