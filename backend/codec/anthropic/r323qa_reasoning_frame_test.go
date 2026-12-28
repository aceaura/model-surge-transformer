package anthropic

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// 轮次323 W23 Lane A：推理分解 output_tokens_details.thinking_tokens 在
// 「上游忽略 stream:true 回整份 JSON」的投影路径（ir.ResponseEvents）里被静默
// 丢掉。投影把全部用量压在 EvMessageDelta、message_start 不带用量；收尾帧虽照写
// output_tokens_details（官方 MessageDeltaUsage 有该键，renderDeltaUsage 写，
// 已被 reasoningtokens_test.go 钉住），但官方 anthropic SDK 的 accumulate_event
// 只从 message_start 读取 output_tokens_details，message_delta 里的分解不会累加进
// get_final_message()（黑盒实测：仅 delta 带分解时最终消息 output_tokens_details
// 为 None；随 message_start 下发则为 thinking_tokens=5）。于是 SDK 消费者的最终
// 消息拿不到推理分解，与非流式分叉，此前无注记。判据与 TTL/地理的
// StreamUsageDetailFrameNote 同款「仅起始帧没兜住时才报」，但措辞按 SDK 累加语义
// 单独区分（收尾帧 schema 其实有槽位，只是 SDK 不读）。

const r323qaReasonNote = "reasoning token breakdown output_tokens_details.thinking_tokens"

// 核心：投影形态（起始帧无用量、推理分解压在收尾帧）必须报出推理分解损耗。
func TestR323QAReplayReasoningBreakdownNoted(t *testing.T) {
	enc, _ := runStream(t,
		ir.Event{Type: ir.EvMessageStart, MessageID: "m1", Model: "m"},
		ir.Event{Type: ir.EvMessageDelta, StopReason: ir.StopEndTurn, Usage: &ir.Usage{
			InputTokens: 10, OutputTokens: 8, ReasoningTokens: 5}},
	)
	if !anyHas(enc.Notes(), r323qaReasonNote) {
		t.Errorf("投影路径丢了推理分解（SDK 只从 message_start 读）却没报：%v", enc.Notes())
	}
}

// 对照 1：真流式形态——推理分解随 message_start 下发，SDK 读得到，不许误报。
func TestR323QAControlGenuineStartDeliversNoNote(t *testing.T) {
	enc, _ := runStream(t,
		ir.Event{Type: ir.EvMessageStart, MessageID: "m1", Model: "m", Usage: &ir.Usage{
			InputTokens: 10, OutputTokens: 0, ReasoningTokens: 3}},
		ir.Event{Type: ir.EvMessageDelta, StopReason: ir.StopEndTurn, Usage: &ir.Usage{OutputTokens: 8}},
	)
	if anyHas(enc.Notes(), r323qaReasonNote) {
		t.Errorf("推理分解已随起始帧下发（SDK 读得到），不该报：%v", enc.Notes())
	}
}

// 对照 2：收尾帧只带聚合总量、无推理分解：不许凭空注记。
func TestR323QAControlNoReasoningNoNote(t *testing.T) {
	enc, _ := runStream(t,
		ir.Event{Type: ir.EvMessageStart, MessageID: "m1", Model: "m"},
		ir.Event{Type: ir.EvMessageDelta, StopReason: ir.StopEndTurn, Usage: &ir.Usage{
			InputTokens: 10, OutputTokens: 8}},
	)
	if anyHas(enc.Notes(), r323qaReasonNote) {
		t.Errorf("无推理分解却报出损耗：%v", enc.Notes())
	}
}

// 抽干式：报过一次后二次调用不重复。
func TestR323QAReasoningNoteDrainedOnce(t *testing.T) {
	enc, _ := runStream(t,
		ir.Event{Type: ir.EvMessageStart, MessageID: "m1", Model: "m"},
		ir.Event{Type: ir.EvMessageDelta, StopReason: ir.StopEndTurn, Usage: &ir.Usage{
			OutputTokens: 8, ReasoningTokens: 5}},
	)
	if first := enc.Notes(); !anyHas(first, r323qaReasonNote) {
		t.Fatalf("首取没报出：%v", first)
	}
	if second := enc.Notes(); anyHas(second, r323qaReasonNote) {
		t.Errorf("同一损耗被重复报出：%v", second)
	}
}

// 对照 3：收尾帧仍照写 output_tokens_details（既有锁定编码不被破坏）——
// 注记是「SDK 累加不到」的如实告知，不是把分解从线格式里删掉。
func TestR323QAControlDeltaStillCarriesDetails(t *testing.T) {
	_, wire := runStream(t,
		ir.Event{Type: ir.EvMessageStart, MessageID: "m1", Model: "m"},
		ir.Event{Type: ir.EvMessageDelta, StopReason: ir.StopEndTurn, Usage: &ir.Usage{
			OutputTokens: 8, ReasoningTokens: 5}},
	)
	if !strings.Contains(wire, `"output_tokens_details":{"thinking_tokens":5}`) {
		t.Errorf("收尾帧的 output_tokens_details 编码被破坏：%s", wire)
	}
}
