package codec_test

// Placement: backend/codec/grounding_support_confidence_note_test.go
// Package: codec_test
//
// gemini 响应侧 groundingMetadata.groundingSupports[].confidenceScores（官方
// google-genai GroundingSupport.confidence_scores，Output only）是接地分段对各
// 引用来源的逐源置信分（[0,1]，与 groundingChunkIndices 等长一一对应，1 最置信）。
// wireGroundingSupport 此前只建模 segment / groundingChunkIndices，confidenceScores
// 没有槽位，json.Unmarshal 静默吞掉，流式 Notes() 与非流式 DecodeResponseLossy
// 都无任何注记。同结构里 segment.text/chunkIndices 已采集进 ir.Citation、
// searchEntryPoint/webSearchQueries 已经 GroundingSearchDropNote 探测报出、
// retrievalMetadata 动态检索置信分已经 GroundingRetrievalDropNote 探测报出，
// 唯独这段逐源置信分既无注释也无注记地蒸发，与「上游给了、IR 无槽位必报」的
// 纪律不对称。以下钉住：流式与非流式同损同报（规则 b）、按候选索引跨帧去重
// 不虚报、camel/snake 双别名、空壳（confidenceScores 缺席/[]/null、supports []）
// 不误报（规则 a）、0 是合法置信分要报；对照组钉住仅带 segment/chunkIndices
// （无置信分）不误报、引用采集不受影响、与 GroundingRetrievalDropNote /
// GroundingSearchDropNote 分账（三者可独立到达）。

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

const r458c3cNoteSub = "dropped grounding support confidence scores"
const r458c3cRetrievalSub = "dropped grounding retrieval metadata"
const r458c3cSearchSub = "dropped grounding search metadata"

func r458c3cHasNote(notes []string, sub string) bool {
	for _, n := range notes {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

func r458c3cCountNote(notes []string, sub string) int {
	n := 0
	for _, note := range notes {
		if strings.Contains(note, sub) {
			n++
		}
	}
	return n
}

func r458c3cNonStream(t *testing.T, body string) (*ir.Response, []string) {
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

func r458c3cStreamNotes(t *testing.T, frames []string) []string {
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

// 非流式：camelCase groundingSupports[].confidenceScores 真载荷要报注记；
// 两条 support 各带置信分仍按候选计一路（不按 support 条数虚报），
// 接地来源引用照常采集（segment/chunkIndices 解码行为不变）。
func TestR458C3CSupportConfidenceNonStreamNote(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris is the capital of France. Lyon is a city in France."}]},"finishReason":"STOP","groundingMetadata":{` +
		`"groundingChunks":[{"web":{"uri":"https://example.com/paris","title":"Paris"}},{"web":{"uri":"https://example.com/lyon","title":"Lyon"}}],` +
		`"groundingSupports":[{"segment":{"text":"Paris is the capital of France."},"groundingChunkIndices":[0],"confidenceScores":[0.92]},` +
		`{"segment":{"text":"Lyon is a city in France."},"groundingChunkIndices":[1],"confidenceScores":[0.75]}]}}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
	resp, notes := r458c3cNonStream(t, body)
	if !r458c3cHasNote(notes, r458c3cNoteSub) {
		t.Fatalf("接地分段逐源置信分静默丢弃无注记：%v", notes)
	}
	if !r458c3cHasNote(notes, "per-source confidence") {
		t.Errorf("注记没点名逐源置信分：%v", notes)
	}
	if r458c3cCountNote(notes, r458c3cNoteSub) != 1 {
		t.Errorf("逐源置信分注记应恰报一条，got %v", notes)
	}
	if !r458c3cHasNote(notes, "from 1 candidate(s)") {
		t.Errorf("两条 support 各带置信分仍应按候选计一路：%v", notes)
	}
	var cits int
	for _, b := range resp.Content {
		cits += len(b.Citations)
	}
	if cits != 2 {
		t.Errorf("接地来源引用采集被破坏：want 2 citations, got %d", cits)
	}
}

// protojson snake_case：support 内层 confidence_scores（camelCase 优先、snake 兜底，
// 与同结构 segment.part_index 的双别名纪律一致）。
func TestR458C3CSupportConfidenceSnakeAlias(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP","groundingMetadata":{` +
		`"groundingChunks":[{"web":{"uri":"https://example.com","title":"Example"}}],` +
		`"groundingSupports":[{"segment":{"text":"Paris."},"groundingChunkIndices":[0],"confidence_scores":[0.42]}]}}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
	_, notes := r458c3cNonStream(t, body)
	if !r458c3cHasNote(notes, r458c3cNoteSub) {
		t.Fatalf("snake_case 逐源置信分没被收下报出：%v", notes)
	}
}

// 0 是合法置信分（「完全不置信」）：非空数组即真载荷，要报注记。
func TestR458C3CSupportConfidenceZeroScoreCounts(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP","groundingMetadata":{` +
		`"groundingChunks":[{"web":{"uri":"https://example.com","title":"Example"}}],` +
		`"groundingSupports":[{"segment":{"text":"Paris."},"groundingChunkIndices":[0],"confidenceScores":[0]}]}}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
	_, notes := r458c3cNonStream(t, body)
	if !r458c3cHasNote(notes, r458c3cNoteSub) {
		t.Fatalf("0 分（合法置信分）被当空壳漏报：%v", notes)
	}
}

// 流式：收尾帧带逐源置信分 → Notes() 报出。
func TestR458C3CSupportConfidenceStreamNote(t *testing.T) {
	f1 := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris is the capital of France."}]}}]}`
	f2 := `{"candidates":[{"index":0,"finishReason":"STOP","groundingMetadata":{"groundingChunks":[{"web":{"uri":"https://example.com","title":"Example"}}],"groundingSupports":[{"segment":{"text":"Paris is the capital of France."},"groundingChunkIndices":[0],"confidenceScores":[0.9]}]}}]}`
	notes := r458c3cStreamNotes(t, []string{f1, f2})
	if !r458c3cHasNote(notes, r458c3cNoteSub) {
		t.Fatalf("流式逐源置信分静默丢弃无注记：%v", notes)
	}
}

// 流式跨帧去重：groundingMetadata 在多帧重复携带全量，同一候选只计一路，不虚报。
func TestR458C3CSupportConfidenceStreamDedup(t *testing.T) {
	gm := `"groundingMetadata":{"groundingSupports":[{"segment":{"text":"Paris."},"groundingChunkIndices":[0],"confidenceScores":[0.9]}]}`
	f1 := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},` + gm + `}]}`
	f2 := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris is the capital."}]},` + gm + `}]}`
	f3 := `{"candidates":[{"index":0,"finishReason":"STOP",` + gm + `}]}`
	notes := r458c3cStreamNotes(t, []string{f1, f2, f3})
	if !r458c3cHasNote(notes, "from 1 candidate(s)") {
		t.Fatalf("重复帧把同一候选的逐源置信分虚报成多路：%v", notes)
	}
	if r458c3cCountNote(notes, r458c3cNoteSub) != 1 {
		t.Errorf("逐源置信分注记跨帧去重后应恰一条，got %v", notes)
	}
}

// 流式只承载 index 0（IR 单响应，与 GroundingSearchDropNote 同纪律）：其余候选整路
// 丢弃，其逐源置信分不另计——只有承载候选计一路，不虚报成多路。
func TestR458C3CSupportConfidenceStreamNonTargetNotCounted(t *testing.T) {
	gm0 := `"groundingMetadata":{"groundingSupports":[{"segment":{"text":"a"},"groundingChunkIndices":[0],"confidenceScores":[0.8]}]}`
	gm1 := `"groundingMetadata":{"groundingSupports":[{"segment":{"text":"b"},"groundingChunkIndices":[0],"confidenceScores":[0.3]}]}`
	f1 := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"a"}]},` + gm0 + `},` +
		`{"index":1,"content":{"role":"model","parts":[{"text":"b"}]},` + gm1 + `}]}`
	f2 := `{"candidates":[{"index":0,"finishReason":"STOP",` + gm0 + `},{"index":1,"finishReason":"STOP",` + gm1 + `}]}`
	notes := r458c3cStreamNotes(t, []string{f1, f2})
	if !r458c3cHasNote(notes, "from 1 candidate(s)") {
		t.Fatalf("只有承载候选 index 0 的逐源置信分应计一路：%v", notes)
	}
	if r458c3cCountNote(notes, r458c3cNoteSub) != 1 {
		t.Errorf("非承载候选的逐源置信分不该另计，got %v", notes)
	}
}

// 规则 b：同一响应按流式与非流式解码报出同一条逐源置信分注记。
func TestR458C3CSupportConfidenceStreamNonStreamParity(t *testing.T) {
	gm := `"groundingMetadata":{"groundingSupports":[{"segment":{"text":"Paris."},"groundingChunkIndices":[0],"confidenceScores":[0.87]}]}`
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP",` + gm + `}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
	_, nsNotes := r458c3cNonStream(t, body)
	frame := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP",` + gm + `}]}`
	sNotes := r458c3cStreamNotes(t, []string{frame})
	var ns, s string
	for _, n := range nsNotes {
		if strings.Contains(n, r458c3cNoteSub) {
			ns = n
		}
	}
	for _, n := range sNotes {
		if strings.Contains(n, r458c3cNoteSub) {
			s = n
		}
	}
	if ns == "" || s == "" {
		t.Fatalf("流式/非流式至少一条路径没报逐源置信分注记：stream=%v nonstream=%v", sNotes, nsNotes)
	}
	if ns != s {
		t.Errorf("流式与非流式注记不一致（违反规则 b）：\n stream=%q\n nonstream=%q", s, ns)
	}
}

// 与 GroundingRetrievalDropNote / GroundingSearchDropNote 分账：逐源置信分 +
// 动态检索置信分 + webSearchQueries 同候选到达，三条注记各自独立报出。
func TestR458C3CSupportConfidenceSeparateAccounting(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP","groundingMetadata":{` +
		`"webSearchQueries":["capital of France"],` +
		`"retrievalMetadata":{"googleSearchDynamicRetrievalScore":0.9},` +
		`"groundingChunks":[{"web":{"uri":"https://example.com","title":"Example"}}],` +
		`"groundingSupports":[{"segment":{"text":"Paris."},"groundingChunkIndices":[0],"confidenceScores":[0.95]}]}}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
	_, notes := r458c3cNonStream(t, body)
	if !r458c3cHasNote(notes, r458c3cNoteSub) {
		t.Fatalf("逐源置信分注记缺失：%v", notes)
	}
	if !r458c3cHasNote(notes, r458c3cRetrievalSub) {
		t.Fatalf("动态检索置信分注记缺失（既有 GroundingRetrievalDropNote 被破坏）：%v", notes)
	}
	if !r458c3cHasNote(notes, r458c3cSearchSub) {
		t.Fatalf("检索查询串注记缺失（既有 GroundingSearchDropNote 被破坏）：%v", notes)
	}
	if r458c3cCountNote(notes, r458c3cNoteSub) != 1 || r458c3cCountNote(notes, r458c3cRetrievalSub) != 1 || r458c3cCountNote(notes, r458c3cSearchSub) != 1 {
		t.Errorf("三条注记应各恰一条独立报出，got %v", notes)
	}
}

// 对照组：仅带 segment/chunkIndices（无置信分）不误报，引用照常采集。
func TestR458C3CSupportConfidenceAbsentNoNote(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP","groundingMetadata":{` +
		`"groundingChunks":[{"web":{"uri":"https://example.com","title":"Example"}}],` +
		`"groundingSupports":[{"segment":{"text":"Paris."},"groundingChunkIndices":[0]}]}}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
	resp, notes := r458c3cNonStream(t, body)
	if r458c3cHasNote(notes, r458c3cNoteSub) {
		t.Errorf("无逐源置信分不该报注记：%v", notes)
	}
	var cits int
	for _, b := range resp.Content {
		cits += len(b.Citations)
	}
	if cits != 1 {
		t.Errorf("接地来源引用采集被破坏：want 1 citation, got %d", cits)
	}
}

// 空壳（confidenceScores 为 []/null/缺席、supports 为 []、groundingMetadata 为 {}）
// 不算载荷：不误报（规则 a）。
func TestR458C3CSupportConfidenceEmptyShellNoNote(t *testing.T) {
	for _, gm := range []string{
		`"groundingMetadata":{"groundingSupports":[{"segment":{"text":"Paris."},"groundingChunkIndices":[0],"confidenceScores":[]}]}`,
		`"groundingMetadata":{"groundingSupports":[{"segment":{"text":"Paris."},"groundingChunkIndices":[0],"confidenceScores":null}]}`,
		`"groundingMetadata":{"groundingSupports":[]}`,
		`"groundingMetadata":{"groundingSupports":[{"segment":{"text":"Paris."}}]}`,
		`"groundingMetadata":{}`,
	} {
		body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP",` + gm + `}],` +
			`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
		_, notes := r458c3cNonStream(t, body)
		if r458c3cHasNote(notes, r458c3cNoteSub) {
			t.Errorf("空壳逐源置信分不该报注记（%s）：%v", gm, notes)
		}
	}
}

// 对照组：完全无 groundingMetadata 的普通响应不误报。
func TestR458C3CSupportConfidencePlainNoNote(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP"}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
	_, notes := r458c3cNonStream(t, body)
	if r458c3cHasNote(notes, r458c3cNoteSub) {
		t.Errorf("普通响应不该报逐源置信分注记：%v", notes)
	}
}