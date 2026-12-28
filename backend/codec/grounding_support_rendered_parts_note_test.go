package codec_test

// Placement: backend/codec/grounding_support_rendered_parts_note_test.go
// Package: codec_test
//
// gemini 响应侧 groundingMetadata.groundingSupports[].renderedParts（官方
// google-genai GroundingSupport.rendered_parts，Output only）是「这段接地文字
// 关联了哪些渲染部件」的索引列表（list[int]，指向 GroundingMetadata 的
// rendered_parts，如图表/图像）。wireGroundingSupport 此前只建模 segment /
// groundingChunkIndices / confidenceScores，renderedParts 没有槽位，
// json.Unmarshal 静默吞掉，流式 Notes() 与非流式 DecodeResponseLossy 都无任何
// 注记。同结构里 segment.text/chunkIndices 已采集进 ir.Citation、confidenceScores
// 已经 GroundingSupportConfidenceDropNote 探测报出、searchEntryPoint/webSearchQueries
// 已经 GroundingSearchDropNote 探测报出、retrievalMetadata 动态检索置信分已经
// GroundingRetrievalDropNote 探测报出，唯独这段渲染部件索引既无注释也无注记地
// 蒸发，与「上游给了、IR 无槽位必报」的纪律不对称。以下钉住：流式与非流式同损
// 同报（规则 b）、按候选索引跨帧去重不虚报、camel/snake 双别名、空壳
// （renderedParts 缺席/[]/null、supports []）不误报（规则 a）、索引 0 是合法值
// 要报；对照组钉住仅带 segment/chunkIndices（无渲染部件索引）不误报、引用采集
// 不受影响、与 GroundingSupportConfidenceDropNote / GroundingRetrievalDropNote /
// GroundingSearchDropNote 分账（四者可独立到达）。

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

const r461d3aNoteSub = "dropped grounding support rendered parts"
const r461d3aConfSub = "dropped grounding support confidence scores"
const r461d3aRetrievalSub = "dropped grounding retrieval metadata"
const r461d3aSearchSub = "dropped grounding search metadata"

func r461d3aHasNote(notes []string, sub string) bool {
	for _, n := range notes {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

func r461d3aCountNote(notes []string, sub string) int {
	n := 0
	for _, note := range notes {
		if strings.Contains(note, sub) {
			n++
		}
	}
	return n
}

func r461d3aNonStream(t *testing.T, body string) (*ir.Response, []string) {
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

func r461d3aStreamNotes(t *testing.T, frames []string) []string {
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

// 非流式：camelCase groundingSupports[].renderedParts 真载荷要报注记；
// 两条 support 各带渲染部件索引仍按候选计一路（不按 support 条数虚报），
// 接地来源引用照常采集（segment/chunkIndices 解码行为不变）。
func TestR461D3ASupportRenderedPartsNonStreamNote(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris is the capital of France. Lyon is a city in France."}]},"finishReason":"STOP","groundingMetadata":{` +
		`"groundingChunks":[{"web":{"uri":"https://example.com/paris","title":"Paris"}},{"web":{"uri":"https://example.com/lyon","title":"Lyon"}}],` +
		`"groundingSupports":[{"segment":{"text":"Paris is the capital of France."},"groundingChunkIndices":[0],"renderedParts":[0]},` +
		`{"segment":{"text":"Lyon is a city in France."},"groundingChunkIndices":[1],"renderedParts":[1,2]}]}}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
	resp, notes := r461d3aNonStream(t, body)
	if !r461d3aHasNote(notes, r461d3aNoteSub) {
		t.Fatalf("接地分段渲染部件索引静默丢弃无注记：%v", notes)
	}
	if !r461d3aHasNote(notes, "rendered-part indices") {
		t.Errorf("注记没点名渲染部件索引：%v", notes)
	}
	if r461d3aCountNote(notes, r461d3aNoteSub) != 1 {
		t.Errorf("渲染部件索引注记应恰报一条，got %v", notes)
	}
	if !r461d3aHasNote(notes, "from 1 candidate(s)") {
		t.Errorf("两条 support 各带渲染部件索引仍应按候选计一路：%v", notes)
	}
	var cits int
	for _, b := range resp.Content {
		cits += len(b.Citations)
	}
	if cits != 2 {
		t.Errorf("接地来源引用采集被破坏：want 2 citations, got %d", cits)
	}
}

// protojson snake_case：support 内层 rendered_parts（camelCase 优先、snake 兜底，
// 与同结构 confidence_scores / segment.part_index 的双别名纪律一致）。
func TestR461D3ASupportRenderedPartsSnakeAlias(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP","groundingMetadata":{` +
		`"groundingChunks":[{"web":{"uri":"https://example.com","title":"Example"}}],` +
		`"groundingSupports":[{"segment":{"text":"Paris."},"groundingChunkIndices":[0],"rendered_parts":[2]}]}}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
	_, notes := r461d3aNonStream(t, body)
	if !r461d3aHasNote(notes, r461d3aNoteSub) {
		t.Fatalf("snake_case 渲染部件索引没被收下报出：%v", notes)
	}
}

// 索引 0 是合法值（指向第一个渲染部件）：非空数组即真载荷，要报注记。
func TestR461D3ASupportRenderedPartsZeroIndexCounts(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP","groundingMetadata":{` +
		`"groundingChunks":[{"web":{"uri":"https://example.com","title":"Example"}}],` +
		`"groundingSupports":[{"segment":{"text":"Paris."},"groundingChunkIndices":[0],"renderedParts":[0]}]}}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
	_, notes := r461d3aNonStream(t, body)
	if !r461d3aHasNote(notes, r461d3aNoteSub) {
		t.Fatalf("索引 0（合法渲染部件索引）被当空壳漏报：%v", notes)
	}
}

// 流式：收尾帧带渲染部件索引 → Notes() 报出。
func TestR461D3ASupportRenderedPartsStreamNote(t *testing.T) {
	f1 := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris is the capital of France."}]}}]}`
	f2 := `{"candidates":[{"index":0,"finishReason":"STOP","groundingMetadata":{"groundingChunks":[{"web":{"uri":"https://example.com","title":"Example"}}],"groundingSupports":[{"segment":{"text":"Paris is the capital of France."},"groundingChunkIndices":[0],"renderedParts":[0]}]}}]}`
	notes := r461d3aStreamNotes(t, []string{f1, f2})
	if !r461d3aHasNote(notes, r461d3aNoteSub) {
		t.Fatalf("流式渲染部件索引静默丢弃无注记：%v", notes)
	}
}

// 流式跨帧去重：groundingMetadata 在多帧重复携带全量，同一候选只计一路，不虚报。
func TestR461D3ASupportRenderedPartsStreamDedup(t *testing.T) {
	gm := `"groundingMetadata":{"groundingSupports":[{"segment":{"text":"Paris."},"groundingChunkIndices":[0],"renderedParts":[0]}]}`
	f1 := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},` + gm + `}]}`
	f2 := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris is the capital."}]},` + gm + `}]}`
	f3 := `{"candidates":[{"index":0,"finishReason":"STOP",` + gm + `}]}`
	notes := r461d3aStreamNotes(t, []string{f1, f2, f3})
	if !r461d3aHasNote(notes, "from 1 candidate(s)") {
		t.Fatalf("重复帧把同一候选的渲染部件索引虚报成多路：%v", notes)
	}
	if r461d3aCountNote(notes, r461d3aNoteSub) != 1 {
		t.Errorf("渲染部件索引注记跨帧去重后应恰一条，got %v", notes)
	}
}

// 流式只承载 index 0（IR 单响应，与 GroundingSearchDropNote 同纪律）：其余候选整路
// 丢弃，其渲染部件索引不另计——只有承载候选计一路，不虚报成多路。
func TestR461D3ASupportRenderedPartsStreamNonTargetNotCounted(t *testing.T) {
	gm0 := `"groundingMetadata":{"groundingSupports":[{"segment":{"text":"a"},"groundingChunkIndices":[0],"renderedParts":[0]}]}`
	gm1 := `"groundingMetadata":{"groundingSupports":[{"segment":{"text":"b"},"groundingChunkIndices":[0],"renderedParts":[1]}]}`
	f1 := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"a"}]},` + gm0 + `},` +
		`{"index":1,"content":{"role":"model","parts":[{"text":"b"}]},` + gm1 + `}]}`
	f2 := `{"candidates":[{"index":0,"finishReason":"STOP",` + gm0 + `},{"index":1,"finishReason":"STOP",` + gm1 + `}]}`
	notes := r461d3aStreamNotes(t, []string{f1, f2})
	if !r461d3aHasNote(notes, "from 1 candidate(s)") {
		t.Fatalf("只有承载候选 index 0 的渲染部件索引应计一路：%v", notes)
	}
	if r461d3aCountNote(notes, r461d3aNoteSub) != 1 {
		t.Errorf("非承载候选的渲染部件索引不该另计，got %v", notes)
	}
}

// 规则 b：同一响应按流式与非流式解码报出同一条渲染部件索引注记。
func TestR461D3ASupportRenderedPartsStreamNonStreamParity(t *testing.T) {
	gm := `"groundingMetadata":{"groundingSupports":[{"segment":{"text":"Paris."},"groundingChunkIndices":[0],"renderedParts":[0,1]}]}`
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP",` + gm + `}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
	_, nsNotes := r461d3aNonStream(t, body)
	frame := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP",` + gm + `}]}`
	sNotes := r461d3aStreamNotes(t, []string{frame})
	var ns, s string
	for _, n := range nsNotes {
		if strings.Contains(n, r461d3aNoteSub) {
			ns = n
		}
	}
	for _, n := range sNotes {
		if strings.Contains(n, r461d3aNoteSub) {
			s = n
		}
	}
	if ns == "" || s == "" {
		t.Fatalf("流式/非流式至少一条路径没报渲染部件索引注记：stream=%v nonstream=%v", sNotes, nsNotes)
	}
	if ns != s {
		t.Errorf("流式与非流式注记不一致（违反规则 b）：\n stream=%q\n nonstream=%q", s, ns)
	}
}

// 与 GroundingSupportConfidenceDropNote / GroundingRetrievalDropNote /
// GroundingSearchDropNote 分账：渲染部件索引 + 逐源置信分 + 动态检索置信分 +
// webSearchQueries 同候选到达，四条注记各自独立报出。
func TestR461D3ASupportRenderedPartsSeparateAccounting(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP","groundingMetadata":{` +
		`"webSearchQueries":["capital of France"],` +
		`"retrievalMetadata":{"googleSearchDynamicRetrievalScore":0.9},` +
		`"groundingChunks":[{"web":{"uri":"https://example.com","title":"Example"}}],` +
		`"groundingSupports":[{"segment":{"text":"Paris."},"groundingChunkIndices":[0],"confidenceScores":[0.95],"renderedParts":[0]}]}}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
	_, notes := r461d3aNonStream(t, body)
	if !r461d3aHasNote(notes, r461d3aNoteSub) {
		t.Fatalf("渲染部件索引注记缺失：%v", notes)
	}
	if !r461d3aHasNote(notes, r461d3aConfSub) {
		t.Fatalf("逐源置信分注记缺失（既有 GroundingSupportConfidenceDropNote 被破坏）：%v", notes)
	}
	if !r461d3aHasNote(notes, r461d3aRetrievalSub) {
		t.Fatalf("动态检索置信分注记缺失（既有 GroundingRetrievalDropNote 被破坏）：%v", notes)
	}
	if !r461d3aHasNote(notes, r461d3aSearchSub) {
		t.Fatalf("检索查询串注记缺失（既有 GroundingSearchDropNote 被破坏）：%v", notes)
	}
	if r461d3aCountNote(notes, r461d3aNoteSub) != 1 || r461d3aCountNote(notes, r461d3aConfSub) != 1 ||
		r461d3aCountNote(notes, r461d3aRetrievalSub) != 1 || r461d3aCountNote(notes, r461d3aSearchSub) != 1 {
		t.Errorf("四条注记应各恰一条独立报出，got %v", notes)
	}
}

// 分账反向：只带渲染部件索引（无逐源置信分）也要报渲染部件索引注记，
// 且不误报逐源置信分注记——二者可独立到达。
func TestR461D3ASupportRenderedPartsAloneWithoutConfidence(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP","groundingMetadata":{` +
		`"groundingChunks":[{"web":{"uri":"https://example.com","title":"Example"}}],` +
		`"groundingSupports":[{"segment":{"text":"Paris."},"groundingChunkIndices":[0],"renderedParts":[1]}]}}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
	_, notes := r461d3aNonStream(t, body)
	if !r461d3aHasNote(notes, r461d3aNoteSub) {
		t.Fatalf("只带渲染部件索引也要报注记：%v", notes)
	}
	if r461d3aHasNote(notes, r461d3aConfSub) {
		t.Errorf("无逐源置信分不该报逐源置信分注记：%v", notes)
	}
}

// 分账反向：只带逐源置信分（无渲染部件索引）报逐源置信分注记，
// 不误报渲染部件索引注记。
func TestR461D3ASupportConfidenceAloneWithoutRenderedParts(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP","groundingMetadata":{` +
		`"groundingChunks":[{"web":{"uri":"https://example.com","title":"Example"}}],` +
		`"groundingSupports":[{"segment":{"text":"Paris."},"groundingChunkIndices":[0],"confidenceScores":[0.9]}]}}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
	_, notes := r461d3aNonStream(t, body)
	if r461d3aHasNote(notes, r461d3aNoteSub) {
		t.Errorf("无渲染部件索引不该报渲染部件索引注记：%v", notes)
	}
	if !r461d3aHasNote(notes, r461d3aConfSub) {
		t.Fatalf("既有逐源置信分注记被破坏：%v", notes)
	}
}

// 对照组：仅带 segment/chunkIndices（无渲染部件索引）不误报，引用照常采集。
func TestR461D3ASupportRenderedPartsAbsentNoNote(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP","groundingMetadata":{` +
		`"groundingChunks":[{"web":{"uri":"https://example.com","title":"Example"}}],` +
		`"groundingSupports":[{"segment":{"text":"Paris."},"groundingChunkIndices":[0]}]}}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
	resp, notes := r461d3aNonStream(t, body)
	if r461d3aHasNote(notes, r461d3aNoteSub) {
		t.Errorf("无渲染部件索引不该报注记：%v", notes)
	}
	var cits int
	for _, b := range resp.Content {
		cits += len(b.Citations)
	}
	if cits != 1 {
		t.Errorf("接地来源引用采集被破坏：want 1 citation, got %d", cits)
	}
}

// 空壳（renderedParts 为 []/null/缺席、supports 为 []、groundingMetadata 为 {}）
// 不算载荷：不误报（规则 a）。
func TestR461D3ASupportRenderedPartsEmptyShellNoNote(t *testing.T) {
	for _, gm := range []string{
		`"groundingMetadata":{"groundingSupports":[{"segment":{"text":"Paris."},"groundingChunkIndices":[0],"renderedParts":[]}]}`,
		`"groundingMetadata":{"groundingSupports":[{"segment":{"text":"Paris."},"groundingChunkIndices":[0],"renderedParts":null}]}`,
		`"groundingMetadata":{"groundingSupports":[]}`,
		`"groundingMetadata":{"groundingSupports":[{"segment":{"text":"Paris."}}]}`,
		`"groundingMetadata":{}`,
	} {
		body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP",` + gm + `}],` +
			`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
		_, notes := r461d3aNonStream(t, body)
		if r461d3aHasNote(notes, r461d3aNoteSub) {
			t.Errorf("空壳渲染部件索引不该报注记（%s）：%v", gm, notes)
		}
	}
}

// 对照组：完全无 groundingMetadata 的普通响应不误报。
func TestR461D3ASupportRenderedPartsPlainNoNote(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP"}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
	_, notes := r461d3aNonStream(t, body)
	if r461d3aHasNote(notes, r461d3aNoteSub) {
		t.Errorf("普通响应不该报渲染部件索引注记：%v", notes)
	}
}
