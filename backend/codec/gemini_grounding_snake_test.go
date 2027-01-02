package codec_test

// Placement: backend/codec/gemini_grounding_snake_test.go
// Package: codec_test
//
// gemini 响应侧 Candidate.groundingMetadata（官方 GroundingMetadata，Output only）
// 承载接地来源块（web/retrievedContext/maps 的 URI/标题）与分段支撑，IR 的 Citation
// 槽位靠 candidateCitationsWithParts 从该键采集；searchEntryPoint/webSearchQueries/
// retrievalMetadata/confidenceScores/renderedParts 各维经 Grounding*DropNote 报损。
// wireCandidate 已建模 groundingMetadata、wireGroundingMetadata 已建模各内层键，但
// 解码只认 camelCase 形态：
//
//   - 候选级蛇形别名 grounding_metadata 未在 wireCandidate.UnmarshalJSON 归一
//     （同候选 finish_reason/safety_ratings/avg_logprobs/logprobs_result/
//     citation_metadata 都已归一），全蛇形响应里该键被 json.Unmarshal 静默吞掉。
//   - 内层集合键只认 groundingChunks/groundingSupports，不认 protojson 蛇形原名
//     grounding_chunks/grounding_supports；分段索引只认 groundingChunkIndices，
//     不认 grounding_chunk_indices；来源块只认 retrievedContext，不认 retrieved_context。
//
// 官方 google-genai Python SDK model_dump() 发全蛇形（grounding_metadata.grounding_chunks
// ...），convert_to_dict 发顶层 camel/嵌套 snake 混合形态。这些规范上游 wire 形态下
// 上游真给了接地来源，代理却无声丢掉整批 URI/标题，连同四条 grounding 注记维一起
// 消失（citations 与 notes 皆空）——字段已建模但解码判据不接受规范上游 wire 形态导致
// 静默丢失。以下钉住：蛇形 protojson 与混合形态在流式与非流式两路径都采集并同判据
// 报出（规则 b），camelCase 既有行为不变、camel 优先于蛇形（加性修复），空壳
// （{} / [] / null）不误报（规则 a），流式跨帧按候选索引去重不受影响。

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
	r491n3aWebURL        = "https://example.com/paris"
	r491n3aCtxURL        = "https://vault.example.com/doc7"
	r491n3aSearchSub     = "grounding search metadata from 1 candidate(s)"
	r491n3aRetrievalSub  = "grounding retrieval metadata from 1 candidate(s)"
	r491n3aConfidenceSub = "grounding support confidence scores from 1 candidate(s)"
	r491n3aRenderedSub   = "grounding support rendered parts from 1 candidate(s)"
)

func r491n3aHasNote(notes []string, sub string) bool {
	for _, n := range notes {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

func r491n3aNonStream(t *testing.T, body string) (*ir.Response, []string) {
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

func r491n3aStream(t *testing.T, frames ...string) ([]ir.Citation, []string) {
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

func r491n3aCites(resp *ir.Response) []ir.Citation {
	var out []ir.Citation
	for _, b := range resp.Content {
		out = append(out, b.Citations...)
	}
	return out
}

// r491n3aAssertGrounding 钉住两条接地来源被采集（web 片段 + retrievedContext）且
// 四条 grounding 注记维同报。
func r491n3aAssertGrounding(t *testing.T, cits []ir.Citation, notes []string) {
	t.Helper()
	if len(cits) != 2 {
		t.Fatalf("期望恰 2 条接地引用，实得 %d：%+v（notes=%v）", len(cits), cits, notes)
	}
	byURL := map[string]ir.Citation{}
	for _, c := range cits {
		byURL[c.URL] = c
	}
	web, ok := byURL[r491n3aWebURL]
	if !ok || web.Title != "Paris - Example" || web.CitedText != "Paris is the capital of France." {
		t.Fatalf("web 接地来源身份/片段丢失：%+v", web)
	}
	ctx, ok := byURL[r491n3aCtxURL]
	if !ok || ctx.Title != "Doc7" || ctx.CitedText != "Paris fact." {
		t.Fatalf("retrievedContext 接地来源身份/片段丢失：%+v", ctx)
	}
	for _, sub := range []string{r491n3aSearchSub, r491n3aRetrievalSub, r491n3aConfidenceSub, r491n3aRenderedSub} {
		if !r491n3aHasNote(notes, sub) {
			t.Fatalf("grounding 注记维静默丢失 %q：%v", sub, notes)
		}
	}
}

// 全蛇形 protojson：grounding_metadata.grounding_chunks/grounding_supports + 蛇形内层。
func TestR491N3ASnakeProtoJSONNonStream(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris is the capital of France."}]},` +
		`"finish_reason":"STOP","grounding_metadata":{"grounding_chunks":[` +
		`{"web":{"uri":"` + r491n3aWebURL + `","title":"Paris - Example"}},` +
		`{"retrieved_context":{"uri":"` + r491n3aCtxURL + `","title":"Doc7","text":"Paris fact."}}],` +
		`"grounding_supports":[{"segment":{"text":"Paris is the capital of France.","part_index":0},` +
		`"grounding_chunk_indices":[0],"confidence_scores":[0.97],"rendered_parts":[2]}],` +
		`"web_search_queries":["capital of France"],"search_entry_point":{"rendered_content":"<div>widget</div>"},` +
		`"retrieval_metadata":{"google_search_dynamic_retrieval_score":0.83}}}],` +
		`"usage_metadata":{"prompt_token_count":10,"candidates_token_count":8,"total_token_count":18}}`
	resp, notes := r491n3aNonStream(t, body)
	r491n3aAssertGrounding(t, r491n3aCites(resp), notes)
}

// 全蛇形 protojson：流式同采同报（规则 b）。
func TestR491N3ASnakeProtoJSONStream(t *testing.T) {
	cits, notes := r491n3aStream(t,
		`{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris is the capital of France."}]},`+
			`"finish_reason":"STOP","grounding_metadata":{"grounding_chunks":[`+
			`{"web":{"uri":"`+r491n3aWebURL+`","title":"Paris - Example"}},`+
			`{"retrieved_context":{"uri":"`+r491n3aCtxURL+`","title":"Doc7","text":"Paris fact."}}],`+
			`"grounding_supports":[{"segment":{"text":"Paris is the capital of France.","part_index":0},`+
			`"grounding_chunk_indices":[0],"confidence_scores":[0.97],"rendered_parts":[2]}],`+
			`"web_search_queries":["capital of France"],"search_entry_point":{"rendered_content":"<div>widget</div>"},`+
			`"retrieval_metadata":{"google_search_dynamic_retrieval_score":0.83}}}],`+
			`"usage_metadata":{"candidates_token_count":8}}`)
	r491n3aAssertGrounding(t, cits, notes)
}

// 混合形态：外层 camel groundingMetadata + 内层蛇形 grounding_chunks/grounding_supports
// （官方 SDK convert_to_dict 的顶层 camel/嵌套 snake 实发形态）。
func TestR491N3AMixedCamelOuterSnakeInnerNonStream(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris is the capital of France."}]},` +
		`"finishReason":"STOP","groundingMetadata":{"grounding_chunks":[` +
		`{"web":{"uri":"` + r491n3aWebURL + `","title":"Paris - Example"}},` +
		`{"retrieved_context":{"uri":"` + r491n3aCtxURL + `","title":"Doc7","text":"Paris fact."}}],` +
		`"grounding_supports":[{"segment":{"text":"Paris is the capital of France.","part_index":0},` +
		`"grounding_chunk_indices":[0],"confidence_scores":[0.97],"rendered_parts":[2]}],` +
		`"web_search_queries":["capital of France"],"search_entry_point":{"rendered_content":"<div>widget</div>"},` +
		`"retrieval_metadata":{"google_search_dynamic_retrieval_score":0.83}}}],` +
		`"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":8,"totalTokenCount":18}}`
	resp, notes := r491n3aNonStream(t, body)
	r491n3aAssertGrounding(t, r491n3aCites(resp), notes)
}

// camelCase 既有行为原样（加性对照）：全 camel 键。
func TestR491N3ACamelControlUnchanged(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris is the capital of France."}]},` +
		`"finishReason":"STOP","groundingMetadata":{"groundingChunks":[` +
		`{"web":{"uri":"` + r491n3aWebURL + `","title":"Paris - Example"}},` +
		`{"retrievedContext":{"uri":"` + r491n3aCtxURL + `","title":"Doc7","text":"Paris fact."}}],` +
		`"groundingSupports":[{"segment":{"text":"Paris is the capital of France.","partIndex":0},` +
		`"groundingChunkIndices":[0],"confidenceScores":[0.97],"renderedParts":[2]}],` +
		`"webSearchQueries":["capital of France"],"searchEntryPoint":{"renderedContent":"<div>widget</div>"},` +
		`"retrievalMetadata":{"googleSearchDynamicRetrievalScore":0.83}}}],` +
		`"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":8,"totalTokenCount":18}}`
	resp, notes := r491n3aNonStream(t, body)
	r491n3aAssertGrounding(t, r491n3aCites(resp), notes)
}

// 候选级 camel 优先：groundingMetadata 与 grounding_metadata 并存时取 camel。
func TestR491N3ACamelOuterPriority(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris is the capital of France."}]},` +
		`"finishReason":"STOP","groundingMetadata":{"groundingChunks":[{"web":{"uri":"` + r491n3aWebURL + `","title":"Paris - Example"}}],` +
		`"groundingSupports":[{"segment":{"text":"Paris is the capital of France."},"groundingChunkIndices":[0]}]},` +
		`"grounding_metadata":{"grounding_chunks":[{"web":{"uri":"https://example.com/snake-rival","title":"Snake Rival"}}],` +
		`"grounding_supports":[{"segment":{"text":"Paris is the capital of France."},"grounding_chunk_indices":[0]}]}}],` +
		`"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":8}}`
	resp, notes := r491n3aNonStream(t, body)
	cits := r491n3aCites(resp)
	if len(cits) != 1 || cits[0].URL != r491n3aWebURL {
		t.Fatalf("候选级 camel 优先被破坏：%+v（notes=%v）", cits, notes)
	}
}

// 空壳不误报（规则 a）：{} / 空数组 / null 都不算载荷，无引用也无 grounding 注记。
func TestR491N3AEmptyShellClean(t *testing.T) {
	for _, shell := range []string{
		`"grounding_metadata":{}`,
		`"grounding_metadata":{"grounding_chunks":[]}`,
		`"grounding_metadata":{"grounding_supports":[]}`,
		`"grounding_metadata":null`,
		`"groundingMetadata":{}`,
	} {
		body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris is the capital of France."}]},` +
			`"finish_reason":"STOP",` + shell + `}],` +
			`"usage_metadata":{"prompt_token_count":10,"candidates_token_count":8}}`
		resp, notes := r491n3aNonStream(t, body)
		if cits := r491n3aCites(resp); len(cits) != 0 {
			t.Fatalf("空壳 %s 误采引用：%+v", shell, cits)
		}
		for _, sub := range []string{r491n3aSearchSub, r491n3aRetrievalSub, r491n3aConfidenceSub, r491n3aRenderedSub} {
			if r491n3aHasNote(notes, sub) {
				t.Fatalf("空壳 %s 误报 grounding 注记：%v", shell, notes)
			}
		}
	}
}

// 流式跨帧按候选索引去重不受别名归一影响：同一候选两帧重发，grounding 注记仍计 1 路。
func TestR491N3AStreamCrossFrameDedup(t *testing.T) {
	frame := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris is the capital of France."}]},` +
		`"finish_reason":"STOP","grounding_metadata":{"grounding_chunks":[{"web":{"uri":"` + r491n3aWebURL + `","title":"Paris - Example"}}],` +
		`"grounding_supports":[{"segment":{"text":"Paris is the capital of France."},"grounding_chunk_indices":[0]}],` +
		`"web_search_queries":["capital of France"]}}],"usage_metadata":{"candidates_token_count":8}}`
	cits, notes := r491n3aStream(t, frame, frame)
	if len(cits) != 1 {
		t.Fatalf("跨帧同 URL 应去重为 1 条，实得 %d：%+v", len(cits), cits)
	}
	if !r491n3aHasNote(notes, r491n3aSearchSub) {
		t.Fatalf("跨帧去重后 search 注记应计 1 路：%v", notes)
	}
}
