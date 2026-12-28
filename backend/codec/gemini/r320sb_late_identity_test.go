package gemini

// Placement: backend/codec/gemini/r320sb_late_identity_test.go  package gemini
//
// Lane B (response identity / echo fidelity): the Gemini stream decoder emitted
// EvMessageStart exactly once from the FIRST frame, reading modelVersion only
// there and responseId into d.messageID. Real upstreams (and the codebase's own
// usage-snapshot lock tests) show a usage-only first frame is canonical: the
// first SSE frame can carry just usageMetadata, with responseId/modelVersion
// arriving on a later frame. Because EvMessageStart never re-fires and the
// terminal EvMessageDelta carried no identity, the aggregated response lost
// both ID and Model. Fix: accumulate modelVersion per frame (like responseId),
// carry Model+MessageID on the terminal EvMessageDelta, and let the aggregator
// accept identity there ("两处都收", same contract as service_tier/fingerprint).

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// r320sbAggregate feeds raw SSE frames through the Gemini stream decoder and
// aggregates the IR events into a non-stream Response (the path non-stream
// clients use). Self-contained helper for this file.
func r320sbAggregate(t *testing.T, raw string) *ir.Response {
	t.Helper()
	dec := newStreamDecoder()
	var agg ir.Aggregator
	scanner := codec.NewFrameScanner(strings.NewReader(raw))
	for scanner.Scan() {
		frame := scanner.Frame()
		events, err := dec.Feed(frame.Event, frame.Data)
		if err != nil {
			t.Fatalf("feed %q: %v", frame.Data, err)
		}
		for _, ev := range events {
			agg.Add(ev)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan: %v", err)
	}
	for _, ev := range dec.Finish() {
		agg.Add(ev)
	}
	return agg.Response()
}

// 缺陷组：首帧只带 usageMetadata（无 responseId/modelVersion），身份到第二帧才出现。
// 修复前 EvMessageStart 定格成空 ID/Model、终止帧不带身份 → 聚合响应丢身份，本断言 FAIL。
func TestR320SBLateIdentitySurvivesUsageOnlyFirstFrame(t *testing.T) {
	raw := "data: {\"usageMetadata\":{\"promptTokenCount\":10}}\n\n" +
		"data: {\"responseId\":\"resp-late-1\",\"modelVersion\":\"gemini-3-pro\"," +
		"\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"hello\"}]}," +
		"\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":10," +
		"\"candidatesTokenCount\":5,\"totalTokenCount\":15}}\n\n"
	resp := r320sbAggregate(t, raw)
	if resp.ID != "resp-late-1" {
		t.Errorf("response ID lost: got %q, want resp-late-1", resp.ID)
	}
	if resp.Model != "gemini-3-pro" {
		t.Errorf("response Model lost: got %q, want gemini-3-pro", resp.Model)
	}
}

// 控制组：身份随首帧到达（常见形态）必须照旧回显。修复前后都 PASS。
func TestR320SBIdentityFirstFrameStillEchoed(t *testing.T) {
	raw := "data: {\"responseId\":\"resp-early-1\",\"modelVersion\":\"gemini-3-flash\"," +
		"\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"hi\"}]}," +
		"\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":3," +
		"\"candidatesTokenCount\":2,\"totalTokenCount\":5}}\n\n"
	resp := r320sbAggregate(t, raw)
	if resp.ID != "resp-early-1" || resp.Model != "gemini-3-flash" {
		t.Fatalf("first-frame identity altered: ID=%q Model=%q", resp.ID, resp.Model)
	}
}

// 控制组：身份先到、后续帧只带 usage（无身份）不得把已确立的身份清零。修复前后都 PASS。
func TestR320SBLateUsageFrameDoesNotClobberIdentity(t *testing.T) {
	raw := "data: {\"responseId\":\"resp-keep-1\",\"modelVersion\":\"gemini-3-pro\"," +
		"\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"ok\"}]}}]}\n\n" +
		"data: {\"candidates\":[{\"finishReason\":\"STOP\"}]," +
		"\"usageMetadata\":{\"promptTokenCount\":4,\"candidatesTokenCount\":1,\"totalTokenCount\":5}}\n\n"
	resp := r320sbAggregate(t, raw)
	if resp.ID != "resp-keep-1" || resp.Model != "gemini-3-pro" {
		t.Fatalf("identity clobbered by late usage-only frame: ID=%q Model=%q", resp.ID, resp.Model)
	}
}
