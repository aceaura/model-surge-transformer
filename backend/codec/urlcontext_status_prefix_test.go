package codec_test

// Placement: backend/codec/urlcontext_status_prefix_test.go
// Package: codec_test
//
// gemini 响应侧 candidates[].urlContextMetadata.urlMetadata[].urlRetrievalStatus
// 的官方规范 wire 形态是**前缀形**：proto 枚举 UrlRetrievalStatus 的值名全部带
// URL_RETRIEVAL_STATUS_ 前缀（URL_RETRIEVAL_STATUS_SUCCESS / _ERROR / _PAYWALL /
// _UNSAFE / _UNSPECIFIED），proto3 JSON 按枚举值名序列化，REST 响应即下发前缀形；
// google-genai types.py 的 UrlRetrievalStatus 也只认前缀形（裸形 SUCCESS 反被
// SDK 判 "not a valid UrlRetrievalStatus"）。candidateCitationsWithParts 的采集
// 判据此前只匹配裸形 case "", "UNSPECIFIED", "SUCCESS"，上游按规范前缀形下发
// URL_RETRIEVAL_STATUS_SUCCESS 时，成功取回的 URL 不被采集为 ir.Citation 且无
// 任何注记——一条模型实际用到的来源静默蒸发（wire 形状损坏）。
//
// 修复是加性的：剥 URL_RETRIEVAL_STATUS_ 前缀归一后匹配，规范前缀形与历史裸形
// 双形同判，成功态（SUCCESS/UNSPECIFIED/空，含前缀形）采集、失败态（ERROR/
// PAYWALL/UNSAFE，含前缀形）仍刻意不采集（模型没读到内容不算引用）。既有裸形
// 锁（gemini/urlcontext_test.go）原样不动、原样 PASS。流式与非流式共用同一
// candidateCitationsWithParts 判据（规则 b）。以下钉住：前缀形成功态被采集
// （pre-fix 漏采）、前缀形失败态不采集、裸形成功态仍采集（与既有锁一致）、
// 双形混合各按语义采集、流式/非流式同判据、与 grounding 同 URL 去重、无文本块
// 时前缀形成功引用计入丢弃注记、对照组无 urlContextMetadata 不误报。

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

func r476i3aNonStream(t *testing.T, body string) (*ir.Response, []string) {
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

func r476i3aStream(t *testing.T, frames []string) (*ir.Response, []string) {
	t.Helper()
	oc, ok := codec.Outbound("gemini")
	if !ok {
		t.Fatal("gemini outbound missing")
	}
	dec := oc.NewStreamDecoder()
	var agg ir.Aggregator
	for _, f := range frames {
		evs, err := dec.Feed("", f)
		if err != nil {
			t.Fatalf("gemini stream Feed: %v", err)
		}
		for _, ev := range evs {
			agg.Add(ev)
		}
	}
	for _, ev := range dec.Finish() {
		agg.Add(ev)
	}
	var notes []string
	if sn, ok := dec.(interface{ Notes() []string }); ok {
		notes = sn.Notes()
	}
	return agg.Response(), notes
}

func r476i3aCits(resp *ir.Response) []ir.Citation {
	var out []ir.Citation
	for _, b := range resp.Content {
		out = append(out, b.Citations...)
	}
	return out
}

func r476i3aHasURL(cits []ir.Citation, url string) bool {
	for _, c := range cits {
		if c.URL == url {
			return true
		}
	}
	return false
}

func r476i3aNoteMentions(notes []string, sub string) bool {
	for _, n := range notes {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

// r476i3aBody 包一个带 urlContextMetadata 的非流式候选响应。
func r476i3aBody(urlMetadata string) string {
	return `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"answer"}]},` +
		`"finishReason":"STOP","urlContextMetadata":{"urlMetadata":[` + urlMetadata + `]}}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":2,"totalTokenCount":7}}`
}

// 前缀形 URL_RETRIEVAL_STATUS_SUCCESS 的 retrievedUrl 必须被采集为 Citation
// （pre-fix：判据只匹配裸形，规范前缀形成功引用静默漏采）。
func TestR476I3APrefixSuccessHarvestedNonStream(t *testing.T) {
	body := r476i3aBody(`{"retrievedUrl":"https://example.com/prefixed-doc","urlRetrievalStatus":"URL_RETRIEVAL_STATUS_SUCCESS"}`)
	resp, notes := r476i3aNonStream(t, body)
	cits := r476i3aCits(resp)
	if len(cits) != 1 {
		t.Fatalf("前缀形 SUCCESS 应采集 1 条引用，得到 %d: %v（规范 wire 形成功引用静默漏采）", len(cits), cits)
	}
	if cits[0].URL != "https://example.com/prefixed-doc" {
		t.Errorf("URL=%q", cits[0].URL)
	}
	if !cits[0].Portable() {
		t.Errorf("有 URL 的 Citation 应 Portable")
	}
	if r476i3aNoteMentions(notes, "prefixed-doc") {
		t.Errorf("成功采集的 URL 不该出现在丢弃注记里：%v", notes)
	}
}

// 前缀形 URL_RETRIEVAL_STATUS_UNSPECIFIED 视为成功（与裸形 UNSPECIFIED 同语义）。
func TestR476I3APrefixUnspecifiedHarvestedNonStream(t *testing.T) {
	body := r476i3aBody(`{"retrievedUrl":"https://example.com/unspec-doc","urlRetrievalStatus":"URL_RETRIEVAL_STATUS_UNSPECIFIED"}`)
	resp, _ := r476i3aNonStream(t, body)
	cits := r476i3aCits(resp)
	if len(cits) != 1 || !r476i3aHasURL(cits, "https://example.com/unspec-doc") {
		t.Fatalf("前缀形 UNSPECIFIED 应采集，得到 %v", cits)
	}
}

// 前缀形失败态 ERROR/PAYWALL/UNSAFE 仍刻意不采集（模型没读到内容不算引用），
// 也不产生丢弃注记（与既有裸形失败态锁同语义）。
func TestR476I3APrefixFailedNotHarvestedNonStream(t *testing.T) {
	body := r476i3aBody(
		`{"retrievedUrl":"https://err.example.com","urlRetrievalStatus":"URL_RETRIEVAL_STATUS_ERROR"},` +
			`{"retrievedUrl":"https://paywall.example.com","urlRetrievalStatus":"URL_RETRIEVAL_STATUS_PAYWALL"},` +
			`{"retrievedUrl":"https://unsafe.example.com","urlRetrievalStatus":"URL_RETRIEVAL_STATUS_UNSAFE"}`)
	resp, notes := r476i3aNonStream(t, body)
	if cits := r476i3aCits(resp); len(cits) != 0 {
		t.Errorf("前缀形失败态不该采集，得到 %d: %v", len(cits), cits)
	}
	for _, host := range []string{"err.example.com", "paywall.example.com", "unsafe.example.com"} {
		if r476i3aNoteMentions(notes, host) {
			t.Errorf("失败态 URL 不该出现在注记里（%s）：%v", host, notes)
		}
	}
}

// 裸形 SUCCESS 仍采集（与既有锁 TestUrlContextSuccessDecodedNonStreaming 一致，
// 加性修复不弱化裸形）。
func TestR476I3ABareSuccessStillHarvested(t *testing.T) {
	body := r476i3aBody(`{"retrievedUrl":"https://example.com/bare-doc","urlRetrievalStatus":"SUCCESS"}`)
	resp, _ := r476i3aNonStream(t, body)
	cits := r476i3aCits(resp)
	if len(cits) != 1 || !r476i3aHasURL(cits, "https://example.com/bare-doc") {
		t.Fatalf("裸形 SUCCESS 应仍采集，得到 %v", cits)
	}
}

// 裸形失败态仍不采集（与既有锁 TestUrlContextFailedStatusNotHarvested 一致）。
func TestR476I3ABareFailedStillNotHarvested(t *testing.T) {
	body := r476i3aBody(
		`{"retrievedUrl":"https://err.example.com","urlRetrievalStatus":"ERROR"},` +
			`{"retrievedUrl":"https://paywall.example.com","urlRetrievalStatus":"PAYWALL"},` +
			`{"retrievedUrl":"https://unsafe.example.com","urlRetrievalStatus":"UNSAFE"}`)
	resp, _ := r476i3aNonStream(t, body)
	if cits := r476i3aCits(resp); len(cits) != 0 {
		t.Errorf("裸形失败态不该采集，得到 %d: %v", len(cits), cits)
	}
}

// 双形混合：前缀形 SUCCESS/UNSPECIFIED + 裸形 SUCCESS 各采集，前缀形 PAYWALL +
// 裸形 UNSAFE 不采集（pre-fix：前缀形成功态漏采，只剩裸形一条）。
func TestR476I3AMixedFormsHarvested(t *testing.T) {
	body := r476i3aBody(
		`{"retrievedUrl":"https://a.example.com","urlRetrievalStatus":"URL_RETRIEVAL_STATUS_SUCCESS"},` +
			`{"retrievedUrl":"https://b.example.com","urlRetrievalStatus":"SUCCESS"},` +
			`{"retrievedUrl":"https://c.example.com","urlRetrievalStatus":"URL_RETRIEVAL_STATUS_PAYWALL"},` +
			`{"retrievedUrl":"https://d.example.com","urlRetrievalStatus":"UNSAFE"},` +
			`{"retrievedUrl":"https://e.example.com","urlRetrievalStatus":"URL_RETRIEVAL_STATUS_UNSPECIFIED"}`)
	resp, _ := r476i3aNonStream(t, body)
	cits := r476i3aCits(resp)
	if len(cits) != 3 {
		t.Fatalf("双形混合应采集 3 条成功引用（a/b/e），得到 %d: %v", len(cits), cits)
	}
	for _, u := range []string{"https://a.example.com", "https://b.example.com", "https://e.example.com"} {
		if !r476i3aHasURL(cits, u) {
			t.Errorf("成功引用 %s 漏采：%v", u, cits)
		}
	}
	for _, u := range []string{"https://c.example.com", "https://d.example.com"} {
		if r476i3aHasURL(cits, u) {
			t.Errorf("失败态 %s 不该采集：%v", u, cits)
		}
	}
}

// 流式：收尾帧带前缀形 SUCCESS，retrievedUrl 经聚合挂到文本块（pre-fix 漏采）。
func TestR476I3APrefixSuccessStream(t *testing.T) {
	f1 := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"answer"}]}}]}`
	f2 := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"answer"}]},"finishReason":"STOP",` +
		`"urlContextMetadata":{"urlMetadata":[{"retrievedUrl":"https://s.example.com","urlRetrievalStatus":"URL_RETRIEVAL_STATUS_SUCCESS"}]}}],` +
		`"usageMetadata":{"candidatesTokenCount":2}}`
	resp, _ := r476i3aStream(t, []string{f1, f2})
	cits := r476i3aCits(resp)
	if len(cits) != 1 || !r476i3aHasURL(cits, "https://s.example.com") {
		t.Fatalf("流式前缀形 SUCCESS 应保全，得到 %v", cits)
	}
}

// 规则 b：同一逻辑响应流式与非流式解码采集到同一前缀形成功引用。
func TestR476I3APrefixStreamNonStreamParity(t *testing.T) {
	um := `"urlContextMetadata":{"urlMetadata":[{"retrievedUrl":"https://parity.example.com","urlRetrievalStatus":"URL_RETRIEVAL_STATUS_SUCCESS"}]}`
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"answer"}]},"finishReason":"STOP",` + um + `}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":2,"totalTokenCount":7}}`
	nsResp, _ := r476i3aNonStream(t, body)
	frame := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"answer"}]},"finishReason":"STOP",` + um + `}]}`
	sResp, _ := r476i3aStream(t, []string{frame})
	ns, s := r476i3aCits(nsResp), r476i3aCits(sResp)
	if len(ns) != 1 || len(s) != 1 {
		t.Fatalf("流式/非流式都应采集 1 条前缀形成功引用：stream=%v nonstream=%v", s, ns)
	}
	if ns[0].URL != s[0].URL {
		t.Errorf("流式与非流式采集不一致（违反规则 b）：stream=%q nonstream=%q", s[0].URL, ns[0].URL)
	}
}

// 前缀形 SUCCESS 与 groundingMetadata 同 URL 时去重，保留先到 grounding 的 title
// （candidateCitationsWithParts 的 seen map，加性修复不破坏去重）。
func TestR476I3APrefixDedupeWithGrounding(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"answer"}]},"finishReason":"STOP",` +
		`"groundingMetadata":{"groundingChunks":[{"web":{"uri":"https://shared.example.com","title":"T"}}]},` +
		`"urlContextMetadata":{"urlMetadata":[{"retrievedUrl":"https://shared.example.com","urlRetrievalStatus":"URL_RETRIEVAL_STATUS_SUCCESS"}]}}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":2,"totalTokenCount":7}}`
	resp, _ := r476i3aNonStream(t, body)
	cits := r476i3aCits(resp)
	if len(cits) != 1 {
		t.Fatalf("同 URL 应去重为 1，得到 %d: %v", len(cits), cits)
	}
	if cits[0].Title != "T" {
		t.Errorf("去重后应保留先到 grounding 的 Title，得到 %q", cits[0].Title)
	}
}

// 对照组：完全无 urlContextMetadata 的普通响应不误报、无引用。
func TestR476I3APlainNoUrlContextControl(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"answer"}]},"finishReason":"STOP"}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":2,"totalTokenCount":7}}`
	resp, notes := r476i3aNonStream(t, body)
	if cits := r476i3aCits(resp); len(cits) != 0 {
		t.Errorf("无 urlContextMetadata 不该有引用，得到 %v", cits)
	}
	if len(notes) != 0 {
		t.Errorf("普通响应不该有误报注记：%v", notes)
	}
}

// 前缀形 SUCCESS 成功采集时不产生虚假丢弃注记（采集是静默成功，非丢弃）。
func TestR476I3APrefixSuccessNoSpuriousNote(t *testing.T) {
	body := r476i3aBody(`{"retrievedUrl":"https://example.com/prefixed-doc","urlRetrievalStatus":"URL_RETRIEVAL_STATUS_SUCCESS"}`)
	_, notes := r476i3aNonStream(t, body)
	if len(notes) != 0 {
		t.Errorf("前缀形成功采集不该产生注记：%v", notes)
	}
}

// 流式无文本块（纯函数调用候选）时，前缀形 SUCCESS 引用计入丢弃注记
// （与既有裸形锁 TestUrlContextNoTextBlockNotedStreaming 同语义；pre-fix 漏采→无注记）。
func TestR476I3APrefixNoTextBlockNotedStream(t *testing.T) {
	frame := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"functionCall":{"name":"f","args":{}}}]},` +
		`"urlContextMetadata":{"urlMetadata":[{"retrievedUrl":"https://x.example.com","urlRetrievalStatus":"URL_RETRIEVAL_STATUS_SUCCESS"}]},` +
		`"finishReason":"STOP"}]}`
	_, notes := r476i3aStream(t, []string{frame})
	if !r476i3aNoteMentions(notes, "citation") {
		t.Fatalf("无文本块时前缀形成功引用应报丢弃，得到 %v", notes)
	}
}

// 流式前缀形失败态不采集、不报引用丢弃注记。
func TestR476I3APrefixFailedNotHarvestedStream(t *testing.T) {
	f1 := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"answer"}]}}]}`
	f2 := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"answer"}]},"finishReason":"STOP",` +
		`"urlContextMetadata":{"urlMetadata":[` +
		`{"retrievedUrl":"https://err.example.com","urlRetrievalStatus":"URL_RETRIEVAL_STATUS_ERROR"},` +
		`{"retrievedUrl":"https://paywall.example.com","urlRetrievalStatus":"URL_RETRIEVAL_STATUS_PAYWALL"}]}}],` +
		`"usageMetadata":{"candidatesTokenCount":2}}`
	resp, notes := r476i3aStream(t, []string{f1, f2})
	if cits := r476i3aCits(resp); len(cits) != 0 {
		t.Errorf("流式前缀形失败态不该采集，得到 %v", cits)
	}
	if r476i3aNoteMentions(notes, "citation") {
		t.Errorf("失败态不该报引用丢弃注记：%v", notes)
	}
}
