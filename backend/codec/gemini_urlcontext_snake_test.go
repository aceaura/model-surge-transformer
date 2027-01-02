package codec_test

// Placement: backend/codec/gemini_urlcontext_snake_test.go
// Package: codec_test
//
// gemini 响应侧 Candidate.urlContextMetadata（官方 UrlContextMetadata，Output only）
// 承载 url_context 工具检索到的来源 URL 与检索状态，IR 的 Citation 槽位靠
// candidateCitationsWithParts 从该键采集（仅 SUCCESS/UNSPECIFIED/空的 URL 算引用）。
// wireCandidate 已建模 urlContextMetadata、wireUrlContextMetadata 已建模 urlMetadata、
// wireUrlMetadata 已建模 retrievedUrl/urlRetrievalStatus，但解码只认 camelCase 形态：
//
//   - 候选级蛇形别名 url_context_metadata 未在 wireCandidate.UnmarshalJSON 归一
//     （同候选 finish_reason/safety_ratings/citation_metadata/grounding_metadata 都已
//     归一），全蛇形响应里该键被 json.Unmarshal 静默吞掉。
//   - 内层集合键只认 urlMetadata，不认 protojson 蛇形原名 url_metadata；来源级只认
//     retrievedUrl/urlRetrievalStatus，不认 retrieved_url/url_retrieval_status。
//
// 官方 google-genai Python SDK model_dump() 发全蛇形（url_context_metadata.url_metadata
// [].retrieved_url/url_retrieval_status），convert_to_dict 发顶层 camel/嵌套 snake 混合。
// 这些规范上游 wire 形态下上游真给了检索来源，代理却无声丢掉整批 URL（citations 为空，
// 也无任何注记）——字段已建模但解码判据不接受规范上游 wire 形态导致静默丢失。以下钉住：
// 蛇形 protojson 与混合形态在流式与非流式两路径都采集（规则 b），camelCase 既有行为不变、
// camel 优先于蛇形（加性修复），非 SUCCESS 状态门控不变，空壳（{} / [] / null）不误采
// （规则 a），流式跨帧同 URL 去重不受影响。状态值 URL_RETRIEVAL_STATUS_ 前缀归一仍由
// candidateCitationsWithParts 既有逻辑处理，本修复只做 wire.go 键名双名兼容。

import (
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

const (
	r491n3bOKURL  = "https://ctx.example.com/a"
	r491n3bErrURL = "https://ctx.example.com/b"
)

func r491n3bNonStream(t *testing.T, body string) (*ir.Response, []string) {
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

func r491n3bStream(t *testing.T, frames ...string) ([]ir.Citation, []string) {
	t.Helper()
	oc, ok := codec.Outbound("gemini")
	if !ok {
		t.Fatal("gemini outbound missing")
	}
	dec := oc.NewStreamDecoder()
	var cits []ir.Citation
	for _, f := range frames {
		evs, err := dec.Feed("", f)
		if err != nil {
			t.Fatalf("gemini stream Feed: %v", err)
		}
		for _, ev := range evs {
			cits = append(cits, ev.Citations...)
		}
	}
	dec.Finish()
	if sn, ok := dec.(interface{ Notes() []string }); ok {
		return cits, sn.Notes()
	}
	t.Fatal("gemini stream decoder does not expose Notes()")
	return nil, nil
}

func r491n3bCites(resp *ir.Response) []ir.Citation {
	var out []ir.Citation
	for _, b := range resp.Content {
		out = append(out, b.Citations...)
	}
	return out
}

// r491n3bAssertHarvested 钉住 SUCCESS 来源被采集、ERROR 来源被门控排除。
func r491n3bAssertHarvested(t *testing.T, cits []ir.Citation) {
	t.Helper()
	if len(cits) != 1 {
		t.Fatalf("期望恰 1 条 url_context 引用（仅 SUCCESS），实得 %d：%+v", len(cits), cits)
	}
	if cits[0].URL != r491n3bOKURL {
		t.Fatalf("url_context 来源身份丢失或被 ERROR 污染：%+v", cits[0])
	}
}

// 全蛇形 protojson：url_context_metadata.url_metadata + 蛇形 retrieved_url/url_retrieval_status。
func TestR491N3BSnakeProtoJSONNonStream(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"See the source."}]},` +
		`"finish_reason":"STOP","url_context_metadata":{"url_metadata":[` +
		`{"retrieved_url":"` + r491n3bOKURL + `","url_retrieval_status":"URL_RETRIEVAL_STATUS_SUCCESS"},` +
		`{"retrieved_url":"` + r491n3bErrURL + `","url_retrieval_status":"URL_RETRIEVAL_STATUS_ERROR"}]}}],` +
		`"usage_metadata":{"prompt_token_count":10,"candidates_token_count":5,"total_token_count":15}}`
	resp, _ := r491n3bNonStream(t, body)
	r491n3bAssertHarvested(t, r491n3bCites(resp))
}

// 全蛇形 protojson：流式同采（规则 b）。
func TestR491N3BSnakeProtoJSONStream(t *testing.T) {
	cits, _ := r491n3bStream(t,
		`{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"See the source."}]},`+
			`"finish_reason":"STOP","url_context_metadata":{"url_metadata":[`+
			`{"retrieved_url":"`+r491n3bOKURL+`","url_retrieval_status":"URL_RETRIEVAL_STATUS_SUCCESS"},`+
			`{"retrieved_url":"`+r491n3bErrURL+`","url_retrieval_status":"URL_RETRIEVAL_STATUS_ERROR"}]}}],`+
			`"usage_metadata":{"candidates_token_count":5}}`)
	r491n3bAssertHarvested(t, cits)
}

// 混合形态：外层 camel urlContextMetadata + 内层蛇形 url_metadata（SDK convert_to_dict）。
func TestR491N3BMixedCamelOuterSnakeInnerNonStream(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"See the source."}]},` +
		`"finishReason":"STOP","urlContextMetadata":{"url_metadata":[` +
		`{"retrieved_url":"` + r491n3bOKURL + `","url_retrieval_status":"URL_RETRIEVAL_STATUS_SUCCESS"},` +
		`{"retrieved_url":"` + r491n3bErrURL + `","url_retrieval_status":"URL_RETRIEVAL_STATUS_ERROR"}]}}],` +
		`"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"totalTokenCount":15}}`
	resp, _ := r491n3bNonStream(t, body)
	r491n3bAssertHarvested(t, r491n3bCites(resp))
}

// camelCase 既有行为原样（加性对照）：全 camel 键 + 前缀形状态。
func TestR491N3BCamelControlUnchanged(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"See the source."}]},` +
		`"finishReason":"STOP","urlContextMetadata":{"urlMetadata":[` +
		`{"retrievedUrl":"` + r491n3bOKURL + `","urlRetrievalStatus":"URL_RETRIEVAL_STATUS_SUCCESS"},` +
		`{"retrievedUrl":"` + r491n3bErrURL + `","urlRetrievalStatus":"URL_RETRIEVAL_STATUS_ERROR"}]}}],` +
		`"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"totalTokenCount":15}}`
	resp, _ := r491n3bNonStream(t, body)
	r491n3bAssertHarvested(t, r491n3bCites(resp))
}

// 候选级 camel 优先：urlContextMetadata 与 url_context_metadata 并存时取 camel。
func TestR491N3BCamelOuterPriority(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"See the source."}]},` +
		`"finishReason":"STOP","urlContextMetadata":{"urlMetadata":[{"retrievedUrl":"` + r491n3bOKURL + `","urlRetrievalStatus":"URL_RETRIEVAL_STATUS_SUCCESS"}]},` +
		`"url_context_metadata":{"url_metadata":[{"retrieved_url":"https://ctx.example.com/snake-rival","url_retrieval_status":"URL_RETRIEVAL_STATUS_SUCCESS"}]}}],` +
		`"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5}}`
	resp, _ := r491n3bNonStream(t, body)
	cits := r491n3bCites(resp)
	if len(cits) != 1 || cits[0].URL != r491n3bOKURL {
		t.Fatalf("候选级 camel 优先被破坏：%+v", cits)
	}
}

// 非 SUCCESS 状态门控不变（蛇形形态）：ERROR/PAYWALL/UNSAFE 都不采集。
func TestR491N3BNonSuccessNotHarvested(t *testing.T) {
	for _, status := range []string{"URL_RETRIEVAL_STATUS_ERROR", "URL_RETRIEVAL_STATUS_PAYWALL", "URL_RETRIEVAL_STATUS_UNSAFE"} {
		body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"See the source."}]},` +
			`"finish_reason":"STOP","url_context_metadata":{"url_metadata":[` +
			`{"retrieved_url":"` + r491n3bErrURL + `","url_retrieval_status":"` + status + `"}]}}],` +
			`"usage_metadata":{"prompt_token_count":10,"candidates_token_count":5}}`
		resp, _ := r491n3bNonStream(t, body)
		if cits := r491n3bCites(resp); len(cits) != 0 {
			t.Fatalf("非 SUCCESS 状态 %s 误采引用：%+v", status, cits)
		}
	}
}

// 空壳不误采（规则 a）：{} / 空数组 / null 都不算载荷。
func TestR491N3BEmptyShellClean(t *testing.T) {
	for _, shell := range []string{
		`"url_context_metadata":{}`,
		`"url_context_metadata":{"url_metadata":[]}`,
		`"url_context_metadata":null`,
		`"urlContextMetadata":{}`,
	} {
		body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"See the source."}]},` +
			`"finish_reason":"STOP",` + shell + `}],` +
			`"usage_metadata":{"prompt_token_count":10,"candidates_token_count":5}}`
		resp, _ := r491n3bNonStream(t, body)
		if cits := r491n3bCites(resp); len(cits) != 0 {
			t.Fatalf("空壳 %s 误采引用：%+v", shell, cits)
		}
	}
}

// 流式跨帧同 URL 去重不受别名归一影响。
func TestR491N3BStreamCrossFrameDedup(t *testing.T) {
	frame := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"See the source."}]},` +
		`"finish_reason":"STOP","url_context_metadata":{"url_metadata":[` +
		`{"retrieved_url":"` + r491n3bOKURL + `","url_retrieval_status":"URL_RETRIEVAL_STATUS_SUCCESS"}]}}],` +
		`"usage_metadata":{"candidates_token_count":5}}`
	cits, _ := r491n3bStream(t, frame, frame)
	if len(cits) != 1 {
		t.Fatalf("跨帧同 URL 应去重为 1 条，实得 %d：%+v", len(cits), cits)
	}
}

// 内层 camel 优先：urlMetadata 与 url_metadata 并存时取 camel。
func TestR491N3BCamelInnerPriority(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"See the source."}]},` +
		`"finishReason":"STOP","urlContextMetadata":{"urlMetadata":[{"retrievedUrl":"` + r491n3bOKURL + `","urlRetrievalStatus":"URL_RETRIEVAL_STATUS_SUCCESS"}],` +
		`"url_metadata":[{"retrieved_url":"https://ctx.example.com/snake-rival","url_retrieval_status":"URL_RETRIEVAL_STATUS_SUCCESS"}]}}],` +
		`"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5}}`
	resp, _ := r491n3bNonStream(t, body)
	cits := r491n3bCites(resp)
	if len(cits) != 1 || cits[0].URL != r491n3bOKURL {
		t.Fatalf("内层 camel 优先被破坏：%+v", cits)
	}
}
