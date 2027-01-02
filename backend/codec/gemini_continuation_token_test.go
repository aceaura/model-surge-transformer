package codec_test

// Placement: backend/codec/gemini_continuation_token_test.go
// Package: codec_test
//
// gemini 响应侧 Candidate 是判别式回执载体。官方 google-genai types.Candidate 在
// finishReason 之外还携带 continuationToken（Output only，opaque bytes，wire 上是
// base64 串）：finishReason=CONTINUATION（或流式中途检查点 finishReason 缺席）时返回，
// 客户端把它放进后续 GenerateContentRequest.continuationToken 才能接着生成
// （_extra_utils.should_continue_generation / can_resume_stream 据此自动续跑，
// _Candidate_from_mldev 显式解析 continuationToken 证明 Gemini API 真发）。
//
// IR 响应模型没有续跑令牌槽位（convertFinishReason 注释在案）。基线只把 CONTINUATION
// 枚举折成 max_tokens 并经 FinishReasonNonSafetyNote 报出**枚举本身**，随附的续跑令牌
// 载荷却既不进 IR 也无任何注记——客户端只看到 length 停因，分不出「普通截断」与
// 「可凭令牌续跑的截断」，续跑能力整段静默蒸发。
//
// 以下钉住 note-only 加性修复：非空续跑令牌经独立构造器 ContinuationTokenDropNote
// 报出（流式按候选索引跨帧去重，非流式同判据规则 b），camel/snake 双名皆收，正文与
// 停因照常不受影响；空串/null 空壳不算真载荷（规则 a）；既有 FinishReasonNonSafetyNote
// 枚举注记保留不取代（分账）；无令牌的正常响应不误报。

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

const (
	r497p3bContSub   = "dropped the continuation token"
	r497p3bOneCand   = "from 1 candidate(s)"
	r497p3bEnumSub   = "the upstream finish reason was CONTINUATION"
	r497p3bToken     = "dG9rLWNvbnRpbnVlLTEyMw=="
	r497p3bCamelBody = `{"candidates":[{"index":0,"content":{"role":"model","parts":[` +
		`{"text":"partial answer"}]},"finishReason":"CONTINUATION","continuationToken":"` + r497p3bToken + `"}],` +
		`"usageMetadata":{"promptTokenCount":6,"candidatesTokenCount":9,"totalTokenCount":15},` +
		`"modelVersion":"gemini-2.5-pro","responseId":"resp_P3x9kLm2p"}`
	r497p3bSnakeBody = `{"candidates":[{"index":0,"content":{"role":"model","parts":[` +
		`{"text":"partial answer"}]},"finish_reason":"CONTINUATION","continuation_token":"` + r497p3bToken + `"}],` +
		`"usage_metadata":{"prompt_token_count":6,"candidates_token_count":9,"total_token_count":15},` +
		`"model_version":"gemini-2.5-pro","response_id":"resp_P3x9kLm2p"}`
	// 中途检查点：finishReason 缺席但携带令牌（is_resumable_finish_reason 含 None）。
	r497p3bCheckpointBody = `{"candidates":[{"index":0,"content":{"role":"model","parts":[` +
		`{"text":"partial answer"}]},"continuationToken":"` + r497p3bToken + `"}],` +
		`"modelVersion":"gemini-2.5-pro","responseId":"resp_P3x9kLm2p"}`
)

func r497p3bHasNote(notes []string, sub string) bool {
	for _, n := range notes {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

func r497p3bNonStream(t *testing.T, body string) (*ir.Response, []string) {
	t.Helper()
	oc, ok := codec.Outbound("gemini")
	if !ok {
		t.Fatal("gemini outbound missing")
	}
	ld, ok := oc.(codec.LossyResponseDecoder)
	if !ok {
		t.Fatal("gemini outbound does not implement LossyResponseDecoder")
	}
	resp, notes, err := ld.DecodeResponseLossy([]byte(body))
	if err != nil {
		t.Fatalf("gemini DecodeResponseLossy: %v", err)
	}
	return resp, notes
}

func r497p3bStreamNotes(t *testing.T, frames ...string) []string {
	t.Helper()
	oc, ok := codec.Outbound("gemini")
	if !ok {
		t.Fatal("gemini outbound missing")
	}
	dec := oc.NewStreamDecoder()
	for _, f := range frames {
		if _, err := dec.Feed("", f); err != nil {
			t.Fatalf("gemini stream Feed: %v", err)
		}
	}
	dec.Finish()
	if sn, ok := dec.(interface{ Notes() []string }); ok {
		return sn.Notes()
	}
	t.Fatal("gemini stream decoder does not expose Notes()")
	return nil
}

// r497p3bAssertContNote 钉住续跑令牌注记报出且候选计数相符。
func r497p3bAssertContNote(t *testing.T, notes []string, countSub string) {
	t.Helper()
	if !r497p3bHasNote(notes, r497p3bContSub) {
		t.Fatalf("续跑令牌静默丢失（无 continuation token 注记）：%v", notes)
	}
	if !r497p3bHasNote(notes, countSub) {
		t.Fatalf("续跑令牌注记候选计数不符（期望 %q）：%v", countSub, notes)
	}
}

// 非流式：CONTINUATION + continuationToken 报续跑令牌注记（1 候选），正文与停因照常。
func TestR497P3BContinuationTokenNonStream(t *testing.T) {
	resp, notes := r497p3bNonStream(t, r497p3bCamelBody)
	r497p3bAssertContNote(t, notes, r497p3bOneCand)
	if resp.StopReason != ir.StopMaxTokens {
		t.Fatalf("CONTINUATION 停因被破坏（期望 max_tokens）：%q", resp.StopReason)
	}
	var texts []string
	for _, b := range resp.Content {
		if b.Type == ir.BlockText {
			texts = append(texts, b.Text)
		}
	}
	if len(texts) != 1 || texts[0] != "partial answer" {
		t.Fatalf("已知正文转发被破坏：%+v", texts)
	}
}

// 流式：同判据同报（规则 b），单帧计 1 候选。
func TestR497P3BContinuationTokenStream(t *testing.T) {
	notes := r497p3bStreamNotes(t, r497p3bCamelBody)
	r497p3bAssertContNote(t, notes, r497p3bOneCand)
}

// 蛇形形态：continuation_token 键名同样收下并报出（protojson 双名兼容）。
func TestR497P3BSnakeContinuationTokenNonStream(t *testing.T) {
	_, notes := r497p3bNonStream(t, r497p3bSnakeBody)
	r497p3bAssertContNote(t, notes, r497p3bOneCand)
}

// 蛇形流式：同判据同报。
func TestR497P3BSnakeContinuationTokenStream(t *testing.T) {
	notes := r497p3bStreamNotes(t, r497p3bSnakeBody)
	r497p3bAssertContNote(t, notes, r497p3bOneCand)
}

// 中途检查点：finishReason 缺席但携带令牌仍报（令牌探测不以 CONTINUATION 枚举为前提）。
func TestR497P3BCheckpointTokenWithoutFinishReason(t *testing.T) {
	_, notes := r497p3bNonStream(t, r497p3bCheckpointBody)
	r497p3bAssertContNote(t, notes, r497p3bOneCand)
}

// 流式跨帧去重：同一候选令牌帧重发两次，按候选索引去重仍计 1 候选。
func TestR497P3BStreamCrossFrameDedup(t *testing.T) {
	notes := r497p3bStreamNotes(t, r497p3bCamelBody, r497p3bCamelBody)
	r497p3bAssertContNote(t, notes, r497p3bOneCand)
}

// 规则 a：空串令牌是空壳（未续跑），不算真载荷、不报注记。
func TestR497P3BEmptyTokenSilent(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[` +
		`{"text":"done"}]},"finishReason":"STOP","continuationToken":""}],` +
		`"modelVersion":"gemini-2.5-pro","responseId":"resp_P3x9kLm2p"}`
	_, notes := r497p3bNonStream(t, body)
	if r497p3bHasNote(notes, r497p3bContSub) {
		t.Fatalf("空串令牌空壳误报注记：%v", notes)
	}
}

// 规则 a：null 令牌是空壳（protojson null=未设），不算真载荷、不报注记。
func TestR497P3BNullTokenSilent(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[` +
		`{"text":"done"}]},"finishReason":"STOP","continuationToken":null}],` +
		`"modelVersion":"gemini-2.5-pro","responseId":"resp_P3x9kLm2p"}`
	_, notes := r497p3bNonStream(t, body)
	if r497p3bHasNote(notes, r497p3bContSub) {
		t.Fatalf("null 令牌空壳误报注记：%v", notes)
	}
}

// 加性对照：无令牌的正常 STOP 响应不误报续跑令牌注记，正文与停因照常。
func TestR497P3BNoTokenControlUnchanged(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[` +
		`{"text":"all done"}]},"finishReason":"STOP"}],` +
		`"modelVersion":"gemini-2.5-pro","responseId":"resp_P3x9kLm2p"}`
	resp, notes := r497p3bNonStream(t, body)
	if r497p3bHasNote(notes, r497p3bContSub) {
		t.Fatalf("无令牌正常响应误报续跑令牌注记：%v", notes)
	}
	if resp.StopReason != ir.StopEndTurn {
		t.Fatalf("正常 STOP 停因被破坏（期望 end_turn）：%q", resp.StopReason)
	}
}

// 分账对照：CONTINUATION 枚举注记（FinishReasonNonSafetyNote）保留，不被令牌注记取代。
func TestR497P3BFinishReasonEnumNoteStillFires(t *testing.T) {
	_, notes := r497p3bNonStream(t, r497p3bCamelBody)
	if !r497p3bHasNote(notes, r497p3bEnumSub) {
		t.Fatalf("既有 CONTINUATION 枚举注记丢失：%v", notes)
	}
}
