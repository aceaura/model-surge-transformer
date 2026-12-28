package codec_test

// Placement: backend/codec/r389sb_grounding_search_note_test.go
// Package: codec_test
//
// gemini 响应侧 groundingMetadata 的 Google Search 检索回执——webSearchQueries
// （模型实际跑过的检索查询串）与 searchEntryPoint（上游渲染好的搜索入口 HTML：
// renderedContent/sdkBlob）——在 wireGroundingMetadata 上没有槽位，json.Unmarshal
// 静默吞掉，流式 Notes() 与非流式 DecodeResponseLossy 都无任何注记。同结构里
// groundingChunks/groundingSupports 已采集进 ir.Citation、urlContextMetadata 已
// 建模报出，唯独这两段检索元数据既无注释也无注记地蒸发，与 SafetyRatings/
// LogProbs/CitationLicense「上游给了、IR 无槽位必报」的纪律不对称。以下钉住：
// 流式与非流式同损同报（规则 b）、按候选索引跨帧去重不虚报、camel/snake 双别名、
// 空壳（查询数组空 / searchEntryPoint 为 {}）不误报；对照组钉住仅带接地来源
// （无检索回执）不误报、引用采集不受影响。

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

const r389sbNoteSub = "dropped grounding search metadata"

func r389sbHasNote(notes []string, sub string) bool {
	for _, n := range notes {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

func r389sbNonStream(t *testing.T, body string) (*ir.Response, []string) {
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

func r389sbStreamNotes(t *testing.T, frames []string) []string {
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

// 非流式：webSearchQueries + searchEntryPoint 都要触发丢弃注记，且接地来源引用照常采集。
func TestR389SBGroundingSearchNonStreamNote(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris is the capital of France."}]},"finishReason":"STOP","groundingMetadata":{` +
		`"webSearchQueries":["capital of France"],"searchEntryPoint":{"renderedContent":"<div>search</div>"},` +
		`"groundingChunks":[{"web":{"uri":"https://example.com","title":"Example"}}],` +
		`"groundingSupports":[{"segment":{"text":"Paris is the capital of France."},"groundingChunkIndices":[0]}]}}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
	resp, notes := r389sbNonStream(t, body)
	if !r389sbHasNote(notes, r389sbNoteSub) {
		t.Fatalf("grounding 检索回执静默丢弃无注记：%v", notes)
	}
	if !r389sbHasNote(notes, "web-search queries") || !r389sbHasNote(notes, "search entry point") {
		t.Errorf("注记没点名查询串与搜索入口：%v", notes)
	}
	var cits int
	for _, b := range resp.Content {
		cits += len(b.Citations)
	}
	if cits != 1 {
		t.Errorf("接地来源引用采集被破坏：want 1 citation, got %d", cits)
	}
}

// 流式：收尾帧带检索回执 → Notes() 报出。
func TestR389SBGroundingSearchStreamNote(t *testing.T) {
	f1 := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris is the capital of France."}]}}]}`
	f2 := `{"candidates":[{"index":0,"finishReason":"STOP","groundingMetadata":{"webSearchQueries":["capital of France"],"searchEntryPoint":{"renderedContent":"<div>search</div>"}}}]}`
	notes := r389sbStreamNotes(t, []string{f1, f2})
	if !r389sbHasNote(notes, r389sbNoteSub) {
		t.Fatalf("流式 grounding 检索回执静默丢弃无注记：%v", notes)
	}
}

// 流式跨帧去重：groundingMetadata 在多帧重复携带全量，同一候选只计一路，不虚报。
func TestR389SBGroundingSearchStreamDedup(t *testing.T) {
	gm := `"groundingMetadata":{"webSearchQueries":["capital of France"],"searchEntryPoint":{"renderedContent":"<div>search</div>"}}`
	f1 := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},` + gm + `}]}`
	f2 := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris is the capital."}]},` + gm + `}]}`
	f3 := `{"candidates":[{"index":0,"finishReason":"STOP",` + gm + `}]}`
	notes := r389sbStreamNotes(t, []string{f1, f2, f3})
	if !r389sbHasNote(notes, "from 1 candidate(s)") {
		t.Fatalf("重复帧把同一候选的检索回执虚报成多路：%v", notes)
	}
}

// protojson snake_case：search_entry_point / web_search_queries / rendered_content。
func TestR389SBGroundingSearchSnakeAlias(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP","groundingMetadata":{` +
		`"web_search_queries":["capital of France"],"search_entry_point":{"rendered_content":"<div>search</div>"}}}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
	_, notes := r389sbNonStream(t, body)
	if !r389sbHasNote(notes, r389sbNoteSub) {
		t.Fatalf("snake_case 检索回执没被收下报出：%v", notes)
	}
}

// 规则 b：同一响应按流式与非流式解码报出同一条检索回执注记。
func TestR389SBGroundingSearchStreamNonStreamParity(t *testing.T) {
	gm := `"groundingMetadata":{"webSearchQueries":["capital of France"],"searchEntryPoint":{"renderedContent":"<div>search</div>"}}`
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP",` + gm + `}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
	_, nsNotes := r389sbNonStream(t, body)
	frame := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP",` + gm + `}]}`
	sNotes := r389sbStreamNotes(t, []string{frame})
	var ns, s string
	for _, n := range nsNotes {
		if strings.Contains(n, r389sbNoteSub) {
			ns = n
		}
	}
	for _, n := range sNotes {
		if strings.Contains(n, r389sbNoteSub) {
			s = n
		}
	}
	if ns == "" || s == "" {
		t.Fatalf("流式/非流式至少一条路径没报检索回执注记：stream=%v nonstream=%v", sNotes, nsNotes)
	}
	if ns != s {
		t.Errorf("流式与非流式注记不一致（违反规则 b）：\n stream=%q\n nonstream=%q", s, ns)
	}
}

// 仅 webSearchQueries（无 searchEntryPoint）也要报出。
func TestR389SBGroundingSearchQueriesOnly(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP","groundingMetadata":{"webSearchQueries":["capital of France"]}}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
	_, notes := r389sbNonStream(t, body)
	if !r389sbHasNote(notes, r389sbNoteSub) {
		t.Fatalf("仅 webSearchQueries 没报注记：%v", notes)
	}
}

// 仅 searchEntryPoint（无 webSearchQueries）也要报出。
func TestR389SBGroundingSearchEntryPointOnly(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP","groundingMetadata":{"searchEntryPoint":{"renderedContent":"<div>search</div>"}}}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
	_, notes := r389sbNonStream(t, body)
	if !r389sbHasNote(notes, r389sbNoteSub) {
		t.Fatalf("仅 searchEntryPoint 没报注记：%v", notes)
	}
}

// 对照组：仅带接地来源（无检索回执）不误报，引用照常采集。
func TestR389SBGroundingSearchAbsentNoNote(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP","groundingMetadata":{` +
		`"groundingChunks":[{"web":{"uri":"https://example.com","title":"Example"}}],` +
		`"groundingSupports":[{"segment":{"text":"Paris."},"groundingChunkIndices":[0]}]}}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
	_, notes := r389sbNonStream(t, body)
	if r389sbHasNote(notes, r389sbNoteSub) {
		t.Errorf("无检索回执不该报注记：%v", notes)
	}
}

// 空壳（查询数组空 / searchEntryPoint 为 {}）不算载荷：不误报（规则 a）。
func TestR389SBGroundingSearchEmptyShellNoNote(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP","groundingMetadata":{"webSearchQueries":[],"searchEntryPoint":{}}}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
	_, notes := r389sbNonStream(t, body)
	if r389sbHasNote(notes, r389sbNoteSub) {
		t.Errorf("空壳检索回执不该报注记：%v", notes)
	}
}
