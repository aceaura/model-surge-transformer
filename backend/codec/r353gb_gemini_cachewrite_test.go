// Placement: backend/codec/r353gb_gemini_cachewrite_test.go
// package codec_test
//
// Lane B (W33): 响应 usage 输入侧缓存 token 跨族映射。
//
// 缓存写入总量（anthropic cache_creation_input_tokens / chat
// prompt_tokens_details.cache_write_tokens / responses input_tokens_details.
// cache_write_tokens）在 IR 里是 Usage.CacheWriteTokens。anthropic/chat/responses
// 三族出站都有对应槽位、原样保全；gemini 的 usageMetadata 只有
// cachedContentTokenCount（缓存命中/读取），没有缓存写入位——encodeUsageMetadata
// 把写入量并进 promptTokenCount 保住聚合总量，但「这批 token 是缓存写入而非新鲜
// 输入」的归因维度蒸发。这与音频/预测/模态明细同属「聚合不丢、细分跨族丢」，
// 后者经 UsageDropDims 报出，缓存写入此前却静默（CacheWriteDetailsKnown=false 时
// 连 TTL 明细注记都不触发）。本测试钉住：gemini 出站（非流式与流式）必须报出
// 缓存写入细分丢弃；三族有槽位者不报；无缓存写入时不报。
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

// r353gbCacheWriteUsage 是一份带缓存写入、但 TTL 明细未知（异族上游常态）的用量。
// CacheWriteDetailsKnown=false 是关键：它让 TTL 明细注记不触发，单独暴露
// 「缓存写入总量细分」这一维是否被报出。
func r353gbCacheWriteUsage() ir.Usage {
	return ir.Usage{
		InputTokens: 100, OutputTokens: 5,
		CacheReadTokens: 40, CacheWriteTokens: 30,
	}
}

func r353gbResp(u ir.Usage) *ir.Response {
	return &ir.Response{
		ID: "msg_r353gb", Model: "m", StopReason: ir.StopEndTurn,
		Content: []ir.Block{{Type: ir.BlockText, Text: "ok"}},
		Usage:   u,
	}
}

func r353gbHas(notes []string, sub string) bool {
	for _, n := range notes {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

func r353gbNonStreamNotes(t *testing.T, name string, resp *ir.Response) ([]byte, []string) {
	t.Helper()
	ic, ok := codec.Inbound(name)
	if !ok {
		t.Fatalf("inbound %q not registered", name)
	}
	le, ok := ic.(codec.LossyResponseEncoder)
	if !ok {
		t.Fatalf("inbound %q is not a LossyResponseEncoder", name)
	}
	body, notes, err := le.EncodeResponseLossy(resp)
	if err != nil {
		t.Fatalf("%s EncodeResponseLossy: %v", name, err)
	}
	return body, notes
}

func r353gbStreamNotes(t *testing.T, name string, u ir.Usage) []string {
	t.Helper()
	ic, ok := codec.Inbound(name)
	if !ok {
		t.Fatalf("inbound %q not registered", name)
	}
	enc := ic.NewStreamEncoder(nil)
	usage := u
	evs := []ir.Event{
		{Type: ir.EvMessageStart, MessageID: "msg_r353gb", Model: "m", Usage: &usage},
		{Type: ir.EvMessageDelta, StopReason: ir.StopEndTurn},
		{Type: ir.EvMessageStop},
	}
	for _, ev := range evs {
		if _, err := enc.Encode(ev); err != nil {
			t.Fatalf("%s Encode %s: %v", name, ev.Type, err)
		}
	}
	enc.Finish()
	sn, ok := enc.(codec.StreamNotes)
	if !ok {
		t.Fatalf("%s stream encoder is not StreamNotes", name)
	}
	return sn.Notes()
}

// 非流式：gemini 出站必须报出缓存写入细分丢弃（聚合总量仍守恒）。
func TestR353GBGeminiNonStreamReportsCacheWriteLoss(t *testing.T) {
	body, notes := r353gbNonStreamNotes(t, codec.ProtocolGemini, r353gbResp(r353gbCacheWriteUsage()))
	if !r353gbHas(notes, "cache write tokens") {
		t.Fatalf("gemini 非流式丢了缓存写入细分却无注记：%v", notes)
	}
	// 聚合总量不丢：promptTokenCount = 新鲜 100 + 命中 40 + 写入 30 = 170。
	if !strings.Contains(string(body), `"promptTokenCount":170`) {
		t.Fatalf("gemini 聚合输入总量应含缓存写入（170）：%s", body)
	}
	// 缓存命中仍单独可见，写入不被误并进命中。
	if !strings.Contains(string(body), `"cachedContentTokenCount":40`) {
		t.Fatalf("gemini 缓存命中量应保真（40）：%s", body)
	}
}

// 流式：同口径报出（与非流式同损同报，规则 b）。
func TestR353GBGeminiStreamReportsCacheWriteLoss(t *testing.T) {
	notes := r353gbStreamNotes(t, codec.ProtocolGemini, r353gbCacheWriteUsage())
	if !r353gbHas(notes, "cache write tokens") {
		t.Fatalf("gemini 流式丢了缓存写入细分却无注记：%v", notes)
	}
}

// 对照组：三族有缓存写入槽位，原样保全、不得误报缓存写入丢弃。
func TestR353GBSlotBearingFamiliesDoNotReportCacheWriteLoss(t *testing.T) {
	for _, name := range []string{codec.ProtocolAnthropic, codec.ProtocolChatCompletions, codec.ProtocolResponses} {
		_, notes := r353gbNonStreamNotes(t, name, r353gbResp(r353gbCacheWriteUsage()))
		if r353gbHas(notes, "cache write tokens") {
			t.Errorf("%s 有缓存写入槽位却误报丢弃：%v", name, notes)
		}
		snotes := r353gbStreamNotes(t, name, r353gbCacheWriteUsage())
		if r353gbHas(snotes, "cache write tokens") {
			t.Errorf("%s 流式有槽位却误报丢弃：%v", name, snotes)
		}
	}
}

// 对照组：无缓存写入时 gemini 不报（注记当且仅当真实丢弃，规则 a）。
func TestR353GBGeminiNoCacheWriteNoNote(t *testing.T) {
	u := ir.Usage{InputTokens: 100, OutputTokens: 5, CacheReadTokens: 40}
	_, notes := r353gbNonStreamNotes(t, codec.ProtocolGemini, r353gbResp(u))
	if r353gbHas(notes, "cache write tokens") {
		t.Errorf("无缓存写入却误报：%v", notes)
	}
	snotes := r353gbStreamNotes(t, codec.ProtocolGemini, u)
	if r353gbHas(snotes, "cache write tokens") {
		t.Errorf("无缓存写入流式却误报：%v", snotes)
	}
}
