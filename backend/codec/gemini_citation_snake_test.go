package codec_test

// Placement: backend/codec/gemini_citation_snake_test.go
// Package: codec_test
//
// gemini 响应侧 Candidate.citationMetadata（官方 CitationMetadata.citationSources，
// Output only）承载模型直接引用来源的 URI/标题。IR 的 Citation 槽位（chat 的
// annotations、anthropic 的 citations 都填它）靠 candidateCitations 从该键采集。
// wireCandidate 已建模 citationMetadata、wireCitationMetadata 已建模 citationSources，
// 但解码只认 camelCase 形态：
//
//   - 候选级蛇形别名 citation_metadata 未在 wireCandidate.UnmarshalJSON 归一
//     （同候选的 finish_reason / safety_ratings / avg_logprobs / logprobs_result
//     都已归一），全蛇形响应里该键被 json.Unmarshal 静默吞掉。
//   - 内层集合键只认 citationSources，不认 protojson 的 proto 原始蛇形名
//     citation_sources，也不认官方 google-genai Python SDK（types.py
//     CitationMetadata 把字段改名为 citations，_rename_citation_sources 校验器
//     只把入站 citationSources 归一过去）model_dump 重序列化发出的 citations。
//   - 来源级出版日期只认 publicationDate，不认蛇形 publication_date，
//     CitationPublicationDateDropNote 在蛇形形态恒不报。
//
// 三种形态下上游真给了引用来源，代理却无声丢掉整批 URI/标题，连同 license 与
// publicationDate 两条注记维一起消失（notes 为空）——字段已建模但解码判据不接受
// 规范上游 wire 形态导致静默丢失。以下钉住：蛇形 protojson、SDK 重序列化、混合
// 形态在流式与非流式两路径都采集并同判据报出（规则 b），camelCase 既有行为不变、
// camel 优先于蛇形与 SDK 改名（加性修复），空壳（{} / [] / null）不误报（规则 a），
// 蛇形空壳出版日期不计数，流式跨帧同 URL 去重不受影响。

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
	r485l3aLicenseSub = "license/attribution string from 1 citation source(s)"
	r485l3aPubDateSub = "publication date from 1 citation source(s)"
	r485l3aURL        = "https://example.com/quoted-source"
	r485l3aTitle      = "Quoted Source"
)

func r485l3aHasNote(notes []string, sub string) bool {
	for _, n := range notes {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

func r485l3aNonStream(t *testing.T, body string) (*ir.Response, []string) {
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

func r485l3aStream(t *testing.T, frames ...string) ([]ir.Citation, []string) {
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

// r485l3aCites 汇总响应里所有块上的引用。
func r485l3aCites(resp *ir.Response) []ir.Citation {
	var out []ir.Citation
	for _, b := range resp.Content {
		out = append(out, b.Citations...)
	}
	return out
}

// r485l3aAssertHarvested 钉住一条来源被采集（URL+标题）且两条注记维同报。
func r485l3aAssertHarvested(t *testing.T, cits []ir.Citation, notes []string) {
	t.Helper()
	if len(cits) != 1 {
		t.Fatalf("期望恰 1 条引用，实得 %d：%+v", len(cits), cits)
	}
	if cits[0].URL != r485l3aURL || cits[0].Title != r485l3aTitle {
		t.Fatalf("引用身份丢失：%+v", cits[0])
	}
	if !r485l3aHasNote(notes, r485l3aLicenseSub) {
		t.Fatalf("license 注记维静默丢失：%v", notes)
	}
	if !r485l3aHasNote(notes, r485l3aPubDateSub) {
		t.Fatalf("publication date 注记维静默丢失：%v", notes)
	}
}

// 全蛇形 protojson：citation_metadata.citation_sources + 蛇形内层载荷。
func TestR485L3ASnakeProtoJSONNonStream(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Quoted fact."}]},` +
		`"finish_reason":"STOP","citation_metadata":{"citation_sources":[{"uri":"` + r485l3aURL +
		`","title":"` + r485l3aTitle + `","start_index":0,"end_index":12,"license":"cc-by-4.0",` +
		`"publication_date":{"year":2024,"month":5,"day":1}}]}}],` +
		`"usage_metadata":{"prompt_token_count":10,"candidates_token_count":5,"total_token_count":15}}`
	resp, notes := r485l3aNonStream(t, body)
	r485l3aAssertHarvested(t, r485l3aCites(resp), notes)
}

// 全蛇形 protojson：流式同采同报（规则 b）。
func TestR485L3ASnakeProtoJSONStream(t *testing.T) {
	cits, notes := r485l3aStream(t,
		`{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Quoted fact."}]},`+
			`"finish_reason":"STOP","citation_metadata":{"citation_sources":[{"uri":"`+r485l3aURL+
			`","title":"`+r485l3aTitle+`","license":"cc-by-4.0","publication_date":{"year":2024}}]}}],`+
			`"usage_metadata":{"candidates_token_count":5}}`)
	r485l3aAssertHarvested(t, cits, notes)
}

// SDK 重序列化形态：citation_metadata.citations（google-genai model_dump 实发键）。
func TestR485L3ASDKDumpNonStream(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Quoted fact."}]},` +
		`"finish_reason":"STOP","citation_metadata":{"citations":[{"uri":"` + r485l3aURL +
		`","title":"` + r485l3aTitle + `","start_index":0,"end_index":12,"license":"cc-by-4.0",` +
		`"publication_date":{"year":2024,"month":5,"day":1}}]}}],` +
		`"usage_metadata":{"prompt_token_count":10,"candidates_token_count":5,"total_token_count":15}}`
	resp, notes := r485l3aNonStream(t, body)
	r485l3aAssertHarvested(t, r485l3aCites(resp), notes)
}

// SDK 重序列化形态：流式同采同报（规则 b）。
func TestR485L3ASDKDumpStream(t *testing.T) {
	cits, notes := r485l3aStream(t,
		`{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Quoted fact."}]},`+
			`"finish_reason":"STOP","citation_metadata":{"citations":[{"uri":"`+r485l3aURL+
			`","title":"`+r485l3aTitle+`","license":"cc-by-4.0","publication_date":{"year":2024}}]}}],`+
			`"usage_metadata":{"candidates_token_count":5}}`)
	r485l3aAssertHarvested(t, cits, notes)
}

// 混合形态：外层 camel citationMetadata + 内层蛇形 citation_sources。
func TestR485L3AMixedCamelOuterSnakeInnerNonStream(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Quoted fact."}]},` +
		`"finishReason":"STOP","citationMetadata":{"citation_sources":[{"uri":"` + r485l3aURL +
		`","title":"` + r485l3aTitle + `","license":"cc-by-4.0","publication_date":{"year":2024}}]}}],` +
		`"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"totalTokenCount":15}}`
	resp, notes := r485l3aNonStream(t, body)
	r485l3aAssertHarvested(t, r485l3aCites(resp), notes)
}

// 混合形态：外层 camel citationMetadata + 内层 SDK 改名 citations。
func TestR485L3AMixedCamelOuterSDKInnerNonStream(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Quoted fact."}]},` +
		`"finishReason":"STOP","citationMetadata":{"citations":[{"uri":"` + r485l3aURL +
		`","title":"` + r485l3aTitle + `","license":"cc-by-4.0","publicationDate":{"year":2024}}]}}],` +
		`"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"totalTokenCount":15}}`
	resp, notes := r485l3aNonStream(t, body)
	r485l3aAssertHarvested(t, r485l3aCites(resp), notes)
}

// camelCase 既有行为原样（加性对照）：citationSources + publicationDate 全 camel。
func TestR485L3ACamelControlUnchanged(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Quoted fact."}]},` +
		`"finishReason":"STOP","citationMetadata":{"citationSources":[{"uri":"` + r485l3aURL +
		`","title":"` + r485l3aTitle + `","startIndex":0,"endIndex":12,"license":"cc-by-4.0",` +
		`"publicationDate":{"year":2024,"month":5,"day":1}}]}}],` +
		`"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"totalTokenCount":15}}`
	resp, notes := r485l3aNonStream(t, body)
	r485l3aAssertHarvested(t, r485l3aCites(resp), notes)
}

// 候选级 camel 优先：citationMetadata 与 citation_metadata 并存时取 camel。
func TestR485L3ACamelOuterPriority(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Quoted fact."}]},` +
		`"finishReason":"STOP","citationMetadata":{"citationSources":[{"uri":"` + r485l3aURL + `","title":"` + r485l3aTitle + `"}]},` +
		`"citation_metadata":{"citation_sources":[{"uri":"https://example.com/snake-rival","title":"Snake Rival"}]}}],` +
		`"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5}}`
	resp, notes := r485l3aNonStream(t, body)
	cits := r485l3aCites(resp)
	if len(cits) != 1 || cits[0].URL != r485l3aURL {
		t.Fatalf("候选级 camel 优先被破坏：%+v（notes=%v）", cits, notes)
	}
}

// 内层 camel 优先：citationSources 与 citations 并存时取 citationSources。
func TestR485L3ACamelInnerPriority(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Quoted fact."}]},` +
		`"finishReason":"STOP","citationMetadata":{"citationSources":[{"uri":"` + r485l3aURL + `","title":"` + r485l3aTitle + `"}],` +
		`"citations":[{"uri":"https://example.com/sdk-rival","title":"SDK Rival"}]}}],` +
		`"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5}}`
	resp, _ := r485l3aNonStream(t, body)
	cits := r485l3aCites(resp)
	if len(cits) != 1 || cits[0].URL != r485l3aURL {
		t.Fatalf("内层 camel 优先被破坏：%+v", cits)
	}
}

// 内层 proto 蛇形优先于 SDK 改名：citation_sources 与 citations 并存取前者。
func TestR485L3ASnakeInnerPriorityOverSDK(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Quoted fact."}]},` +
		`"finish_reason":"STOP","citation_metadata":{"citation_sources":[{"uri":"` + r485l3aURL + `","title":"` + r485l3aTitle + `"}],` +
		`"citations":[{"uri":"https://example.com/sdk-rival","title":"SDK Rival"}]}}],` +
		`"usage_metadata":{"prompt_token_count":10,"candidates_token_count":5}}`
	resp, _ := r485l3aNonStream(t, body)
	cits := r485l3aCites(resp)
	if len(cits) != 1 || cits[0].URL != r485l3aURL {
		t.Fatalf("内层蛇形优先于 SDK 改名被破坏：%+v", cits)
	}
}

// 空壳不误报（规则 a）：{} / 空数组 / null 都不算载荷，无引用也无注记。
func TestR485L3AEmptyShellClean(t *testing.T) {
	for _, shell := range []string{
		`"citation_metadata":{}`,
		`"citation_metadata":{"citation_sources":[]}`,
		`"citation_metadata":{"citations":[]}`,
		`"citation_metadata":null`,
		`"citationMetadata":{}`,
	} {
		body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Quoted fact."}]},` +
			`"finish_reason":"STOP",` + shell + `}],` +
			`"usage_metadata":{"prompt_token_count":10,"candidates_token_count":5}}`
		resp, notes := r485l3aNonStream(t, body)
		if cits := r485l3aCites(resp); len(cits) != 0 {
			t.Fatalf("空壳 %s 误采引用：%+v", shell, cits)
		}
		if r485l3aHasNote(notes, "license/attribution") || r485l3aHasNote(notes, "publication date") {
			t.Fatalf("空壳 %s 误报注记：%v", shell, notes)
		}
	}
}

// 蛇形空壳出版日期不计数（规则 a）：publication_date:{} 非真载荷。
func TestR485L3APubDateEmptyShellNotCounted(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Quoted fact."}]},` +
		`"finish_reason":"STOP","citation_metadata":{"citation_sources":[{"uri":"` + r485l3aURL +
		`","title":"` + r485l3aTitle + `","license":"cc-by-4.0","publication_date":{}}]}}],` +
		`"usage_metadata":{"prompt_token_count":10,"candidates_token_count":5}}`
	resp, notes := r485l3aNonStream(t, body)
	if cits := r485l3aCites(resp); len(cits) != 1 || cits[0].URL != r485l3aURL {
		t.Fatalf("空壳出版日期不应影响来源采集：%+v", cits)
	}
	if !r485l3aHasNote(notes, r485l3aLicenseSub) {
		t.Fatalf("license 注记应照常报出：%v", notes)
	}
	if r485l3aHasNote(notes, "publication date") {
		t.Fatalf("空壳出版日期误报注记：%v", notes)
	}
}

// 流式跨帧同 URL 去重不受别名归一影响。
func TestR485L3AStreamCrossFrameDedup(t *testing.T) {
	frame := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Quoted fact."}]},` +
		`"finish_reason":"STOP","citation_metadata":{"citation_sources":[{"uri":"` + r485l3aURL +
		`","title":"` + r485l3aTitle + `"}]}}],"usage_metadata":{"candidates_token_count":5}}`
	cits, _ := r485l3aStream(t, frame, frame)
	if len(cits) != 1 {
		t.Fatalf("跨帧同 URL 应去重为 1 条，实得 %d：%+v", len(cits), cits)
	}
}
