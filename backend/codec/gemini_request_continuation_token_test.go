package codec_test

// Placement: backend/codec/gemini_request_continuation_token_test.go
// Package: codec_test
//
// gemini 请求侧顶层 continuationToken（官方 google-genai
// GenerateContentConfig.continuation_token，opaque bytes，wire 上是 urlsafe-base64
// 串）入站丢弃注记如实性。该键经 _GenerateContentConfig_to_mldev 写在请求体顶层
// continuationToken（models.py:1434-1439）：客户端手动续跑或 SDK 默认开启的
// automatic_continuation 自动续跑循环（_extra_utils.prepare_continuation_config
// 注入令牌，models.py:6043-6060 默认 default_enabled=True）把它放进后续
// :generateContent 请求，要求上游从上一轮 finishReason=CONTINUATION 的检查点接着
// 生成（types.py:7245-7251）。IR 请求模型没有承载续跑令牌的槽位（ir/ 全包无
// continuation 维），跨族转发必然落空，同族 gemini 出站 wireRequest 也不承载。
// 修复前该顶层键后端-wide 未建模、入站静默吞掉、零注记——上游真给了、IR 无槽、
// 无任何报出，属 silent-drop。续跑请求被当成全新生成，客户端自动续跑循环拿到的是
// 从头重生的内容而非接续。与 cachedContent/safetySettings 同纪律：收下、不转发、
// 报一条可去重注记。与响应侧 ContinuationTokenDropNote 分账：那条报上游回执里的
// 令牌被丢，这条报客户端请求里带来的令牌被丢。
//
// 官方 SDK 线上双名（protojson）：_GenerateContentConfig_to_mldev 发顶层 camel
// continuationToken；model_dump 原样发 snake continuation_token；model_validate
// 两名都收（GP MockTransport 真实抓包证实 explicit 与 automatic 续跑 follow-up
// 两形都带顶层 continuationToken）。以下钉住：camel 与 snake 真值都报出且措辞一致
// （可跨形态去重）；camel 优先、snake 兜底（与 cachedContent 同规）；空串/null/缺席
// 一律不报（规则 a）；非字符串畸形值不引入新拒收路径（json.RawMessage 透传，严格
// 增量）；同族出站不合成该键；contents 解码与 sibling cachedContent 注记不受扰动。

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// gctokNote 是请求侧 continuationToken 丢弃注记的精确措辞（固定，可去重）。
const gctokNote = "dropped continuationToken from gemini request: IR carries no resume-token slot, so the request is forwarded as a fresh generation instead of continuing from the previous CONTINUATION checkpoint"

// gctokToken 是官方 urlsafe-base64 续跑令牌（b"tok-continue-123"）。
const gctokToken = "dG9rLWNvbnRpbnVlLTEyMw=="

// gctokSDKBody 是官方 google-genai 3.12.0 经 MockTransport 捕获的真实出站请求体
// （automatic_continuation follow-up：顶层 camel continuationToken + generationConfig），
// 补上代理入站 body.model。
const gctokSDKBody = `{"model":"gemini-2.5-pro","contents":[{"parts":[{"text":"hi"}],"role":"user"}],` +
	`"continuationToken":"` + gctokToken + `","generationConfig":{}}`

// gctokDecode 解码 gemini 请求体，失败即终止。
func gctokDecode(t *testing.T, body string) *ir.Request {
	t.Helper()
	ic, ok := codec.Inbound("gemini")
	if !ok {
		t.Fatal("gemini inbound missing")
	}
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("gemini DecodeRequest: %v", err)
	}
	return req
}

// gctokContNotes 挑出点名请求侧 continuationToken 的注记（精确措辞匹配，避免
// 误匹配响应侧 "dropped the continuation token from N candidate(s)"）。
func gctokContNotes(notes []string) []string {
	var out []string
	for _, n := range notes {
		if strings.Contains(n, "dropped continuationToken from gemini request") {
			out = append(out, n)
		}
	}
	return out
}

// gctokWantNote 断言恰有一条请求侧 continuationToken 注记且措辞精确匹配。
func gctokWantNote(t *testing.T, req *ir.Request) {
	t.Helper()
	got := gctokContNotes(req.DecodeNotes)
	if len(got) != 1 {
		t.Fatalf("请求侧 continuationToken 注记应恰报一条，实得 %d：%v", len(got), req.DecodeNotes)
	}
	if got[0] != gctokNote {
		t.Fatalf("注记措辞不符：\n got %q\nwant %q", got[0], gctokNote)
	}
}

// gctokWantNoNote 断言没有任何请求侧 continuationToken 注记。
func gctokWantNoNote(t *testing.T, req *ir.Request) {
	t.Helper()
	if got := gctokContNotes(req.DecodeNotes); len(got) != 0 {
		t.Fatalf("不应报请求侧 continuationToken 注记，实得：%v", got)
	}
}

// TestR509T3CRequestContCamelNote 核心失败断言：官方 _GenerateContentConfig_to_mldev
// 线上形态（顶层 camel continuationToken）。修复前该键未建模、静默吞掉、零注记
// （FAIL）；修复后恰报一条精确措辞注记（PASS）。
func TestR509T3CRequestContCamelNote(t *testing.T) {
	req := gctokDecode(t, `{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],`+
		`"continuationToken":"`+gctokToken+`"}`)
	gctokWantNote(t, req)
}

// TestR509T3CRequestContSnakeNote 核心失败断言：model_dump 原样蛇形顶层键
// continuation_token。修复前静默丢（FAIL）；修复后报出，措辞与 camel 完全一致
// （跨形态可去重）（PASS）。
func TestR509T3CRequestContSnakeNote(t *testing.T) {
	req := gctokDecode(t, `{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],`+
		`"continuation_token":"`+gctokToken+`"}`)
	gctokWantNote(t, req)
}

// TestR509T3CRequestContFullSnakeNote 核心失败断言：全蛇形 protojson 请求
// （system_instruction + generation_config + continuation_token 原名）同样收下并报出。
func TestR509T3CRequestContFullSnakeNote(t *testing.T) {
	req := gctokDecode(t, `{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],`+
		`"system_instruction":{"parts":[{"text":"sys"}]},"generation_config":{"temperature":0.7},`+
		`"continuation_token":"`+gctokToken+`"}`)
	gctokWantNote(t, req)
}

// TestR509T3CRequestContSDKWireNote 核心失败断言：官方 SDK 经 MockTransport 捕获的
// 真实完整请求体（automatic_continuation follow-up，顶层 camel continuationToken）。
// 修复前整段续跑意图静默蒸发（FAIL）；修复后报出（PASS）。
func TestR509T3CRequestContSDKWireNote(t *testing.T) {
	req := gctokDecode(t, gctokSDKBody)
	gctokWantNote(t, req)
}

// TestR509T3CRequestContCamelPreferred 对照组：camel 与 snake 双键并存时 camelCase
// 优先（与 cachedContent 同规：camel 为非空字符串时取 camel，否则回退 snake）。
// camel 真值 + snake 异值 → 报一条；camel 空串 + snake 真值 → 回退 snake 报一条；
// camel null + snake 真值 → 回退 snake 报一条。
func TestR509T3CRequestContCamelPreferred(t *testing.T) {
	req := gctokDecode(t, `{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],`+
		`"continuationToken":"`+gctokToken+`","continuation_token":"b3RoZXItdG9rZW4="}`)
	gctokWantNote(t, req)

	req = gctokDecode(t, `{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],`+
		`"continuationToken":"","continuation_token":"`+gctokToken+`"}`)
	gctokWantNote(t, req)

	req = gctokDecode(t, `{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],`+
		`"continuationToken":null,"continuation_token":"`+gctokToken+`"}`)
	gctokWantNote(t, req)
}

// TestR509T3CRequestContEmptyNullAbsentNoNote 对照组（规则 a）：空串是显式空壳、
// null/缺席是没提续跑要求，一律不算丢弃、不报注记，避免朴素存在性判据假阳性。
func TestR509T3CRequestContEmptyNullAbsentNoNote(t *testing.T) {
	bodies := []string{
		`{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}]}`,
		`{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],"continuationToken":""}`,
		`{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],"continuationToken":null}`,
		`{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],"continuation_token":""}`,
		`{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],"continuation_token":null}`,
	}
	for i, body := range bodies {
		req := gctokDecode(t, body)
		if got := gctokContNotes(req.DecodeNotes); len(got) != 0 {
			t.Errorf("case %d 空串/null/缺席不应报注记，实得：%v", i, got)
		}
	}
}

// TestR509T3CRequestContMalformedNoNewReject 对照组（严格增量）：非字符串畸形值
// （数字 1、对象 {}、数组 []、布尔 true）以 json.RawMessage 透传，不引入新的拒收
// 路径——DecodeRequest 不得报错，且只有非空 JSON 字符串触发注记，故一律不报。
func TestR509T3CRequestContMalformedNoNewReject(t *testing.T) {
	bodies := []string{
		`{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],"continuationToken":1}`,
		`{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],"continuationToken":{}}`,
		`{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],"continuationToken":[]}`,
		`{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],"continuationToken":true}`,
		`{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],"continuation_token":1}`,
	}
	for i, body := range bodies {
		ic, ok := codec.Inbound("gemini")
		if !ok {
			t.Fatal("gemini inbound missing")
		}
		req, err := ic.DecodeRequest([]byte(body))
		if err != nil {
			t.Errorf("case %d 畸形值不应引入新拒收路径，却报错：%v", i, err)
			continue
		}
		if got := gctokContNotes(req.DecodeNotes); len(got) != 0 {
			t.Errorf("case %d 非字符串畸形值不应报注记，实得：%v", i, got)
		}
	}
}

// TestR509T3CRequestContNotForwarded 对照组（note-only 纪律）：收下但不转发。同族
// gemini 出站不得合成 continuationToken / continuation_token 任何键。
func TestR509T3CRequestContNotForwarded(t *testing.T) {
	req := gctokDecode(t, gctokSDKBody)
	oc, ok := codec.Outbound("gemini")
	if !ok {
		t.Fatal("gemini outbound missing")
	}
	body, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("gemini EncodeRequest: %v", err)
	}
	s := string(body)
	for _, unwanted := range []string{"continuationToken", "continuation_token"} {
		if strings.Contains(s, unwanted) {
			t.Errorf("同族出站不应携带续跑令牌维度，却出现 %q：%s", unwanted, s)
		}
	}
}

// TestR509T3CRequestContCachedContentNoteUnchanged 对照组（候选独立性）：sibling
// cachedContent 注记与请求侧 continuationToken 注记各自独立报出，措辞互不扰动。
// cachedContent 既有精确措辞不变，新注记叠加。修复前新注记缺席（FAIL）。
func TestR509T3CRequestContCachedContentNoteUnchanged(t *testing.T) {
	req := gctokDecode(t, `{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],`+
		`"cachedContent":"cachedContents/abc123","continuationToken":"`+gctokToken+`"}`)
	gctokWantNote(t, req)
	var cached []string
	for _, n := range req.DecodeNotes {
		if strings.Contains(n, "dropped cachedContent") {
			cached = append(cached, n)
		}
	}
	want := `dropped cachedContent "cachedContents/abc123" from gemini request: IR carries no explicit cache-resource reference`
	if len(cached) != 1 || cached[0] != want {
		t.Fatalf("cachedContent 注记被扰动：\n got %v\nwant [%q]", cached, want)
	}
}

// TestR509T3CRequestContContentsUnchanged 对照组：continuationToken 在场不扰动既有
// contents 解码（user 文本消息存活）。修复前后皆 PASS。
func TestR509T3CRequestContContentsUnchanged(t *testing.T) {
	req := gctokDecode(t, gctokSDKBody)
	if len(req.Messages) != 1 {
		t.Fatalf("user 消息应存活，实得 messages=%d", len(req.Messages))
	}
	if req.Messages[0].Role != ir.RoleUser || len(req.Messages[0].Content) != 1 || req.Messages[0].Content[0].Text != "hi" {
		t.Fatalf("contents 解码被扰动：%+v", req.Messages[0])
	}
}
