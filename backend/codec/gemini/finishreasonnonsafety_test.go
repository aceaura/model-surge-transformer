package gemini

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// gemini 只有精确 8 个安全枚举折进 IR 的 content_filter。MALFORMED_* 无可用工具块
// 时发可重试 ErrUpstream（补救=重试而非改措辞）；OTHER / LANGUAGE / 未识别新枚举
// 映非安全停因 end_turn 并回带原枚举注记（FinishReasonNonSafetyNote），绝不贴
// content_filter 标签误导客户端。以下钉住分类器与非安全注记（规则 a/b）。

const nonSafetyNoteSub = "not a content-safety block"

// 分类器：安全 8 枚举与 STOP/MAX_TOKENS/未指定/空不报非安全注记；其余非安全类报。
func TestFinishReasonNonSafetyClassification(t *testing.T) {
	quiet := []string{
		"", "FINISH_REASON_UNSPECIFIED", "STOP", "MAX_TOKENS",
		"SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII",
		"IMAGE_SAFETY", "IMAGE_PROHIBITED_CONTENT", "IMAGE_RECITATION",
	}
	for _, s := range quiet {
		if finishReasonNeedsNonSafetyNote(s) {
			t.Errorf("finishReasonNeedsNonSafetyNote(%q) = true，安全/正常枚举不应报", s)
		}
	}
	for _, s := range []string{
		"OTHER", "LANGUAGE", "MALFORMED_FUNCTION_CALL", "MALFORMED_RESPONSE",
		"IMAGE_OTHER", "SOME_FUTURE_REASON", "WEIRD",
	} {
		if !finishReasonNeedsNonSafetyNote(s) {
			t.Errorf("finishReasonNeedsNonSafetyNote(%q) = false，非安全类枚举应回带原值", s)
		}
	}
}

// 非流式：MALFORMED_FUNCTION_CALL 无可用工具块（只有半截文本）→ 可重试 ErrUpstream。
func TestMalformedFunctionCallNoToolErrorsNonStreaming(t *testing.T) {
	body := []byte(`{"candidates":[{"index":0,"content":{"parts":[{"text":"hi"}]},` +
		`"finishReason":"MALFORMED_FUNCTION_CALL","finishMessage":"bad json"}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":1}}`)
	_, notes, err := DecodeResponseLossy(body)
	_ = notes
	irErr, ok := err.(*ir.Error)
	if !ok || irErr == nil {
		t.Fatalf("无可用工具块的 MALFORMED_FUNCTION_CALL 应返回 *ir.Error，实得 %T %v", err, err)
	}
	if irErr.Kind != ir.ErrUpstream || !irErr.Retryable || irErr.StatusCode != 502 || irErr.Code != "malformed_function_call" {
		t.Errorf("错误形状不符（want ErrUpstream retryable 502 code=malformed_function_call）：%+v", irErr)
	}
	if !strings.Contains(irErr.Message, "MALFORMED_FUNCTION_CALL") || !strings.Contains(irErr.Message, "bad json") {
		t.Errorf("错误消息应带原枚举与 finishMessage：%s", irErr.Message)
	}
}

// 流式：MALFORMED_FUNCTION_CALL 无可用工具块 → Finish 发一次 EvError，终态 failed，SawErrorEvent=true。
func TestMalformedFunctionCallNoToolErrorsStreaming(t *testing.T) {
	dec := newStreamDecoder()
	_, err := dec.Feed("", `{"candidates":[{"index":0,"content":{"parts":[{"text":"hi"}]},`+
		`"finishReason":"MALFORMED_FUNCTION_CALL"}],"usageMetadata":{"candidatesTokenCount":1}}`)
	if err != nil {
		t.Fatalf("Feed: %v", err)
	}
	evs := dec.Finish()
	var sawErr *ir.Error
	for _, ev := range evs {
		if ev.Type == ir.EvMessageStop || ev.Type == ir.EvMessageDelta {
			t.Errorf("MALFORMED_* 无工具块流不得发成功终止事件 %v", ev.Type)
		}
		if ev.Type == ir.EvError {
			sawErr = ev.Err
		}
	}
	if sawErr == nil || !sawErr.Retryable || sawErr.StatusCode != 502 {
		t.Fatalf("Finish 应发可重试 ErrUpstream，实得 %+v (events=%v)", sawErr, evs)
	}
	ti := dec.TerminalInfo()
	if !ti.SawErrorEvent || ti.State != ir.TerminalFailed || ti.ErrorKind != ir.ErrUpstream {
		t.Errorf("TerminalInfo 未反映失败态：%+v", ti)
	}
}

// MALFORMED_FUNCTION_CALL 带完整可用 functionCall 块 → 不发错误，停因提升为 tool_use。
func TestMalformedFunctionCallWithToolSucceeds(t *testing.T) {
	body := []byte(`{"candidates":[{"index":0,"content":{"parts":[{"functionCall":{"name":"get_weather","args":{"city":"SH"}}}]},` +
		`"finishReason":"MALFORMED_FUNCTION_CALL"}]}`)
	resp, notes, err := DecodeResponseLossy(body)
	if err != nil {
		t.Fatalf("带可用工具块的 MALFORMED_* 不应报错: %v", err)
	}
	if resp.StopReason != ir.StopToolUse {
		t.Errorf("带可用工具块应提升为 tool_use，实得 %q", resp.StopReason)
	}
	if !anyNoteContains(notes, nonSafetyNoteSub) || !anyNoteContains(notes, "MALFORMED_FUNCTION_CALL") {
		t.Errorf("非安全原枚举注记缺失：%v", notes)
	}

	dec := newStreamDecoder()
	if _, err := dec.Feed("", string(body)); err != nil {
		t.Fatalf("stream Feed: %v", err)
	}
	evs := dec.Finish()
	for _, ev := range evs {
		if ev.Type == ir.EvError {
			t.Fatalf("带可用工具块的流不应发 EvError：%v", ev.Err)
		}
	}
	ti := dec.TerminalInfo()
	if ti.StopReason != ir.StopToolUse || ti.SawErrorEvent {
		t.Errorf("流式带可用工具块终态应为 tool_use：%+v", ti)
	}
}

// 非流式：未识别枚举映非安全 end_turn 并回带原枚举。
func TestUnknownFinishReasonNotedNonStreaming(t *testing.T) {
	body := []byte(`{"candidates":[{"index":0,"content":{"parts":[{"text":"hi"}]},` +
		`"finishReason":"SOME_FUTURE_REASON"}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":1}}`)
	resp, notes, err := DecodeResponseLossy(body)
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	if resp.StopReason != ir.StopEndTurn {
		t.Errorf("未识别枚举应映非安全 end_turn，实得 %q", resp.StopReason)
	}
	if !anyNoteContains(notes, nonSafetyNoteSub) || !anyNoteContains(notes, "SOME_FUTURE_REASON") {
		t.Errorf("未识别枚举注记缺失：%v", notes)
	}
}

// 非流式：OTHER / LANGUAGE 映非安全 end_turn 而非 content_filter。
func TestOtherAndLanguageNotContentFilter(t *testing.T) {
	for _, reason := range []string{"OTHER", "LANGUAGE"} {
		body := []byte(`{"candidates":[{"index":0,"content":{"parts":[{"text":"hi"}]},"finishReason":"` + reason + `"}]}`)
		resp, notes, err := DecodeResponseLossy(body)
		if err != nil {
			t.Fatalf("%s DecodeResponseLossy: %v", reason, err)
		}
		if resp.StopReason != ir.StopEndTurn {
			t.Errorf("%s 应映 end_turn，实得 %q", reason, resp.StopReason)
		}
		if !anyNoteContains(notes, reason) {
			t.Errorf("%s 原枚举注记缺失：%v", reason, notes)
		}
	}
}

// 安全 8 枚举逐一验证：折成 content_filter 且不报非安全注记（规则 a/b）。
func TestExactEightSafetyEnumsMapContentFilterNoNote(t *testing.T) {
	safety := []string{
		"SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII",
		"IMAGE_SAFETY", "IMAGE_PROHIBITED_CONTENT", "IMAGE_RECITATION",
	}
	for _, r := range safety {
		body := []byte(`{"candidates":[{"index":0,"content":{"parts":[{"text":"hi"}]},"finishReason":"` + r + `"}]}`)
		resp, notes, err := DecodeResponseLossy(body)
		if err != nil {
			t.Fatalf("%s DecodeResponseLossy: %v", r, err)
		}
		if resp.StopReason != ir.StopContentFilter {
			t.Errorf("%s 应映 content_filter，实得 %q", r, resp.StopReason)
		}
		if anyNoteContains(notes, nonSafetyNoteSub) {
			t.Errorf("%s 不应报非安全注记：%v", r, notes)
		}
	}
}

// BlockReason 门控：无候选 parts 时才报输入侧拦截；有候选输出时不覆盖停因。
func TestBlockReasonOnlyWithoutCandidateOutput(t *testing.T) {
	// 1. 非流式：无候选 → content_filter + block reason 注记。
	r1, n1, err := DecodeResponseLossy([]byte(`{"promptFeedback":{"blockReason":"PROHIBITED_CONTENT"},"candidates":[]}`))
	if err != nil || r1.StopReason != ir.StopContentFilter || !anyNoteContains(n1, "block reason") {
		t.Errorf("无候选时 blockReason 应判输入侧拦截: resp=%+v notes=%v err=%v", r1, n1, err)
	}
	// 2. 非流式：BLOCK_REASON_UNSPECIFIED 占位值不算拦截。
	r2, _, err := DecodeResponseLossy([]byte(`{"promptFeedback":{"blockReason":"BLOCK_REASON_UNSPECIFIED"},"candidates":[{"index":0,"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`))
	if err != nil || r2.StopReason != ir.StopEndTurn {
		t.Errorf("BLOCK_REASON_UNSPECIFIED 不应判拦截: %+v err=%v", r2, err)
	}
	// 3. 非流式：有候选 parts 输出时 blockReason 不覆盖 finishReason。
	r3, n3, err := DecodeResponseLossy([]byte(`{"promptFeedback":{"blockReason":"OTHER"},"candidates":[{"index":0,"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`))
	if err != nil || r3.StopReason != ir.StopEndTurn {
		t.Errorf("有候选输出时 blockReason 不得覆盖停因: %+v notes=%v err=%v", r3, n3, err)
	}
	// 4. 非流式：无候选 + FINISH_REASON_UNSPECIFIED 或空 candidates 候选无 parts，blockReason 不被空值擦除。
	r4, _, err := DecodeResponseLossy([]byte(`{"promptFeedback":{"blockReason":"SAFETY"},"candidates":[{"index":0,"finishReason":"FINISH_REASON_UNSPECIFIED"}]}`))
	if err != nil || r4.StopReason != ir.StopContentFilter {
		t.Errorf("FINISH_REASON_UNSPECIFIED 不得擦掉 blockReason 停因: %+v err=%v", r4, err)
	}
	// 5. 流式：候选已有文本输出后再来带 blockReason 的收尾帧，不覆盖 end_turn。
	dec := newStreamDecoder()
	if _, err := dec.Feed("", `{"candidates":[{"index":0,"content":{"parts":[{"text":"hello"}]}}]}`); err != nil {
		t.Fatal(err)
	}
	if _, err := dec.Feed("", `{"promptFeedback":{"blockReason":"SAFETY"},"candidates":[{"index":0,"finishReason":"STOP"}]}`); err != nil {
		t.Fatal(err)
	}
	dec.Finish()
	if ti := dec.TerminalInfo(); ti.StopReason != ir.StopEndTurn {
		t.Errorf("流式已有候选输出时 blockReason 不得覆盖 end_turn: %+v", ti)
	}
}
