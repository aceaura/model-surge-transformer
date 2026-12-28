package codec_test

// Placement: backend/codec/r413n2c_grounding_retrieval_note_test.go
// Package: codec_test
//
// gemini 响应侧 groundingMetadata.retrievalMetadata（官方 google-genai
// GroundingMetadata.retrieval_metadata，Output only）携带动态检索置信分
// googleSearchDynamicRetrievalScore（[0,1]，开启 Google Search grounding +
// dynamic retrieval 时填充，用来决定是否触发搜索）。wireGroundingMetadata 此前
// 没有该子字段槽位，json.Unmarshal 静默吞掉，流式 Notes() 与非流式
// DecodeResponseLossy 都无任何注记。同结构里 groundingChunks/groundingSupports
// 已采集进 ir.Citation、searchEntryPoint/webSearchQueries 已经 GroundingSearchDropNote
// 探测报出，唯独这段检索置信分既无注释也无注记地蒸发，与 SafetyRatings/LogProbs/
// GroundingSearch「上游给了、IR 无槽位必报」的纪律不对称。以下钉住：流式与非流式
// 同损同报（规则 b）、按候选索引跨帧去重不虚报、camel/snake 双别名、空壳
// （retrievalMetadata 为 {} / 分值缺席）不误报、0 是合法分值要报；对照组钉住仅带
// 接地来源（无检索置信分）不误报、引用采集不受影响、与 GroundingSearchDropNote 分账。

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

const r413n2cNoteSub = "dropped grounding retrieval metadata"
const r413n2cSearchSub = "dropped grounding search metadata"

func r413n2cHasNote(notes []string, sub string) bool {
	for _, n := range notes {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

func r413n2cCountNote(notes []string, sub string) int {
	n := 0
	for _, note := range notes {
		if strings.Contains(note, sub) {
			n++
		}
	}
	return n
}

func r413n2cNonStream(t *testing.T, body string) (*ir.Response, []string) {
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

func r413n2cStreamNotes(t *testing.T, frames []string) []string {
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

// 非流式：camelCase retrievalMetadata.googleSearchDynamicRetrievalScore 真载荷要报注记，
// 且接地来源引用照常采集（groundingChunks/groundingSupports 解码行为不变）。
func TestR413N2CRetrievalNonStreamNote(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris is the capital of France."}]},"finishReason":"STOP","groundingMetadata":{` +
		`"retrievalMetadata":{"googleSearchDynamicRetrievalScore":0.87},` +
		`"groundingChunks":[{"web":{"uri":"https://example.com","title":"Example"}}],` +
		`"groundingSupports":[{"segment":{"text":"Paris is the capital of France."},"groundingChunkIndices":[0]}]}}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
	resp, notes := r413n2cNonStream(t, body)
	if !r413n2cHasNote(notes, r413n2cNoteSub) {
		t.Fatalf("动态检索置信分静默丢弃无注记：%v", notes)
	}
	if !r413n2cHasNote(notes, "dynamic-retrieval confidence score") {
		t.Errorf("注记没点名动态检索置信分：%v", notes)
	}
	if r413n2cCountNote(notes, r413n2cNoteSub) != 1 {
		t.Errorf("检索置信分注记应恰报一条，got %v", notes)
	}
	var cits int
	for _, b := range resp.Content {
		cits += len(b.Citations)
	}
	if cits != 1 {
		t.Errorf("接地来源引用采集被破坏：want 1 citation, got %d", cits)
	}
}

// protojson snake_case：retrieval_metadata / google_search_dynamic_retrieval_score。
func TestR413N2CRetrievalSnakeAlias(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP","groundingMetadata":{` +
		`"retrieval_metadata":{"google_search_dynamic_retrieval_score":0.42}}}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
	_, notes := r413n2cNonStream(t, body)
	if !r413n2cHasNote(notes, r413n2cNoteSub) {
		t.Fatalf("snake_case 检索置信分没被收下报出：%v", notes)
	}
}

// 0 是合法分值（「搜索无帮助」）：指针非 nil 即真载荷，要报注记。
func TestR413N2CRetrievalZeroScoreCounts(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP","groundingMetadata":{` +
		`"retrievalMetadata":{"googleSearchDynamicRetrievalScore":0}}}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
	_, notes := r413n2cNonStream(t, body)
	if !r413n2cHasNote(notes, r413n2cNoteSub) {
		t.Fatalf("0 分（合法分值）被当空壳漏报：%v", notes)
	}
}

// 流式：收尾帧带检索置信分 → Notes() 报出。
func TestR413N2CRetrievalStreamNote(t *testing.T) {
	f1 := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris is the capital of France."}]}}]}`
	f2 := `{"candidates":[{"index":0,"finishReason":"STOP","groundingMetadata":{"retrievalMetadata":{"googleSearchDynamicRetrievalScore":0.87}}}]}`
	notes := r413n2cStreamNotes(t, []string{f1, f2})
	if !r413n2cHasNote(notes, r413n2cNoteSub) {
		t.Fatalf("流式动态检索置信分静默丢弃无注记：%v", notes)
	}
}

// 流式跨帧去重：groundingMetadata 在多帧重复携带全量，同一候选只计一路，不虚报。
func TestR413N2CRetrievalStreamDedup(t *testing.T) {
	gm := `"groundingMetadata":{"retrievalMetadata":{"googleSearchDynamicRetrievalScore":0.87}}`
	f1 := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},` + gm + `}]}`
	f2 := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris is the capital."}]},` + gm + `}]}`
	f3 := `{"candidates":[{"index":0,"finishReason":"STOP",` + gm + `}]}`
	notes := r413n2cStreamNotes(t, []string{f1, f2, f3})
	if !r413n2cHasNote(notes, "from 1 candidate(s)") {
		t.Fatalf("重复帧把同一候选的检索置信分虚报成多路：%v", notes)
	}
	if r413n2cCountNote(notes, r413n2cNoteSub) != 1 {
		t.Errorf("检索置信分注记跨帧去重后应恰一条，got %v", notes)
	}
}

// 流式只承载 index 0（IR 单响应，与 GroundingSearchDropNote 同纪律）：其余候选整路
// 丢弃（droppedCandIdx），其检索置信分不另计——只有承载候选计一路，不虚报成多路。
func TestR413N2CRetrievalStreamNonTargetNotCounted(t *testing.T) {
	gm0 := `"groundingMetadata":{"retrievalMetadata":{"googleSearchDynamicRetrievalScore":0.8}}`
	gm1 := `"groundingMetadata":{"retrievalMetadata":{"googleSearchDynamicRetrievalScore":0.3}}`
	f1 := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"a"}]},` + gm0 + `},` +
		`{"index":1,"content":{"role":"model","parts":[{"text":"b"}]},` + gm1 + `}]}`
	f2 := `{"candidates":[{"index":0,"finishReason":"STOP",` + gm0 + `},{"index":1,"finishReason":"STOP",` + gm1 + `}]}`
	notes := r413n2cStreamNotes(t, []string{f1, f2})
	if !r413n2cHasNote(notes, "from 1 candidate(s)") {
		t.Fatalf("只有承载候选 index 0 的检索置信分应计一路：%v", notes)
	}
	if r413n2cCountNote(notes, r413n2cNoteSub) != 1 {
		t.Errorf("非承载候选的检索置信分不该另计，got %v", notes)
	}
}

// 规则 b：同一响应按流式与非流式解码报出同一条检索置信分注记。
func TestR413N2CRetrievalStreamNonStreamParity(t *testing.T) {
	gm := `"groundingMetadata":{"retrievalMetadata":{"googleSearchDynamicRetrievalScore":0.87}}`
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP",` + gm + `}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
	_, nsNotes := r413n2cNonStream(t, body)
	frame := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP",` + gm + `}]}`
	sNotes := r413n2cStreamNotes(t, []string{frame})
	var ns, s string
	for _, n := range nsNotes {
		if strings.Contains(n, r413n2cNoteSub) {
			ns = n
		}
	}
	for _, n := range sNotes {
		if strings.Contains(n, r413n2cNoteSub) {
			s = n
		}
	}
	if ns == "" || s == "" {
		t.Fatalf("流式/非流式至少一条路径没报检索置信分注记：stream=%v nonstream=%v", sNotes, nsNotes)
	}
	if ns != s {
		t.Errorf("流式与非流式注记不一致（违反规则 b）：\n stream=%q\n nonstream=%q", s, ns)
	}
}

// 与 GroundingSearchDropNote 分账：检索置信分 + webSearchQueries 同候选到达，两条注记各自独立报出。
func TestR413N2CRetrievalSeparateFromSearchNote(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP","groundingMetadata":{` +
		`"webSearchQueries":["capital of France"],"retrievalMetadata":{"googleSearchDynamicRetrievalScore":0.9}}}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
	_, notes := r413n2cNonStream(t, body)
	if !r413n2cHasNote(notes, r413n2cNoteSub) {
		t.Fatalf("检索置信分注记缺失：%v", notes)
	}
	if !r413n2cHasNote(notes, r413n2cSearchSub) {
		t.Fatalf("检索查询串注记缺失（既有 GroundingSearchDropNote 被破坏）：%v", notes)
	}
	if r413n2cCountNote(notes, r413n2cNoteSub) != 1 || r413n2cCountNote(notes, r413n2cSearchSub) != 1 {
		t.Errorf("两条注记应各恰一条独立报出，got %v", notes)
	}
}

// 对照组：仅带接地来源（无检索置信分）不误报，引用照常采集。
func TestR413N2CRetrievalAbsentNoNote(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP","groundingMetadata":{` +
		`"groundingChunks":[{"web":{"uri":"https://example.com","title":"Example"}}],` +
		`"groundingSupports":[{"segment":{"text":"Paris."},"groundingChunkIndices":[0]}]}}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
	resp, notes := r413n2cNonStream(t, body)
	if r413n2cHasNote(notes, r413n2cNoteSub) {
		t.Errorf("无检索置信分不该报注记：%v", notes)
	}
	var cits int
	for _, b := range resp.Content {
		cits += len(b.Citations)
	}
	if cits != 1 {
		t.Errorf("接地来源引用采集被破坏：want 1 citation, got %d", cits)
	}
}

// 空壳（retrievalMetadata 为 {} / 分值缺席）不算载荷：不误报（规则 a）。
func TestR413N2CRetrievalEmptyShellNoNote(t *testing.T) {
	for _, gm := range []string{
		`"groundingMetadata":{"retrievalMetadata":{}}`,
		`"groundingMetadata":{"retrievalMetadata":{"googleSearchDynamicRetrievalScore":null}}`,
		`"groundingMetadata":{}`,
	} {
		body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP",` + gm + `}],` +
			`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
		_, notes := r413n2cNonStream(t, body)
		if r413n2cHasNote(notes, r413n2cNoteSub) {
			t.Errorf("空壳检索置信分不该报注记（%s）：%v", gm, notes)
		}
	}
}

// 对照组：完全无 groundingMetadata 的普通响应不误报。
func TestR413N2CRetrievalPlainNoNote(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Paris."}]},"finishReason":"STOP"}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":8,"totalTokenCount":13}}`
	_, notes := r413n2cNonStream(t, body)
	if r413n2cHasNote(notes, r413n2cNoteSub) {
		t.Errorf("普通响应不该报检索置信分注记：%v", notes)
	}
}
