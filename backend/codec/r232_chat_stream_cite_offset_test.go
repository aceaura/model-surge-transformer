package codec_test

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

type r227wStreamAnn struct {
	Index     *int
	URL       string
	Title     string
	Start     int
	End       int
	CitedText string
}

// 通过真实 Anthropic SSE -> IR StreamDecoder -> Chat StreamEncoder 链路产出 Chat SSE，
// 再解析出拼接正文与所有 delta.annotations（不引用任何未导出符号）。
func r227wAnthropicSSEToChatStream(t *testing.T, sseFrames []string) (string, []r227wStreamAnn) {
	t.Helper()
	antOut, ok := codec.Outbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("anthropic outbound missing")
	}
	dec := antOut.NewStreamDecoder()
	chatIc, ok := codec.Inbound(codec.ProtocolChatCompletions)
	if !ok {
		t.Fatal("chat_completions inbound missing")
	}
	enc := chatIc.NewStreamEncoder(&ir.Request{Model: "claude-sonnet-4-6", Stream: true})

	var outSSE strings.Builder
	runEvents := func(evs []ir.Event) {
		for _, ev := range evs {
			frames, err := enc.Encode(ev)
			if err != nil {
				t.Fatalf("chat stream Encode: %v", err)
			}
			for _, f := range frames {
				outSSE.Write(f)
				outSSE.WriteByte('\n')
			}
		}
	}
	for _, f := range sseFrames {
		typ, data, ok := strings.Cut(f, "|")
		if !ok {
			t.Fatalf("bad test frame spec %q", f)
		}
		evs, err := dec.Feed(typ, data)
		if err != nil {
			t.Fatalf("anthropic stream Feed(%s): %v", typ, err)
		}
		runEvents(evs)
	}
	runEvents(dec.Finish())
	for _, f := range enc.Finish() {
		outSSE.Write(f)
		outSSE.WriteByte('\n')
	}

	var content strings.Builder
	var anns []r227wStreamAnn
	for _, line := range strings.Split(outSSE.String(), "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		payload := strings.TrimPrefix(line, "data: ")
		if payload == "[DONE]" {
			continue
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content     string `json:"content"`
					Annotations []struct {
						Index       *int   `json:"index"`
						Type        string `json:"type"`
						URLCitation struct {
							URL        string `json:"url"`
							Title      string `json:"title"`
							StartIndex int    `json:"start_index"`
							EndIndex   int    `json:"end_index"`
							CitedText  string `json:"cited_text"`
						} `json:"url_citation"`
					} `json:"annotations"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			t.Fatalf("chat SSE chunk unmarshal: %v (%s)", err, payload)
		}
		for _, ch := range chunk.Choices {
			content.WriteString(ch.Delta.Content)
			for _, a := range ch.Delta.Annotations {
				anns = append(anns, r227wStreamAnn{
					Index: a.Index, URL: a.URLCitation.URL, Title: a.URLCitation.Title,
					Start: a.URLCitation.StartIndex, End: a.URLCitation.EndIndex, CitedText: a.URLCitation.CitedText,
				})
			}
		}
	}
	return content.String(), anns
}

func r227wTextFrames() []string {
	return []string{
		`message_start|{"type":"message_start","message":{"id":"msg_01R227W","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[],"stop_reason":null,"usage":{"input_tokens":10,"output_tokens":1}}}`,
	}
}

func r227wBlockFrames(idx int, text, citeJSON string) []string {
	si := strconv.Itoa(idx)
	frames := []string{
		`content_block_start|{"type":"content_block_start","index":` + si + `,"content_block":{"type":"text","text":""}}`,
	}
	if text != "" {
		b, _ := json.Marshal(text)
		frames = append(frames, `content_block_delta|{"type":"content_block_delta","index":`+si+`,"delta":{"type":"text_delta","text":`+string(b)+`}}`)
	}
	if citeJSON != "" {
		frames = append(frames, `content_block_delta|{"type":"content_block_delta","index":`+si+`,"delta":{"type":"citations_delta","citation":`+citeJSON+`}}`)
	}
	frames = append(frames, `content_block_stop|{"type":"content_block_stop","index":`+si+`}`)
	return frames
}

func r227wTailFrames() []string {
	return []string{
		`message_delta|{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":8}}`,
		`message_stop|{"type":"message_stop"}`,
	}
}

func sliceRunes(s string, start, end int) (string, bool) {
	r := []rune(s)
	if start < 0 || end < start || end > len(r) {
		return "", false
	}
	return string(r[start:end]), true
}

// 第 2 个文本块上的引用：Chat annotations 必须落在整条消息拼接文本坐标
// （含前序文本块偏移，rune 计），不能退化为本块局部偏移。
func TestR227WChatStreamCitationOffsetsAfterFirstTextBlock(t *testing.T) {
	frames := r227wTextFrames()
	frames = append(frames, r227wBlockFrames(0, "你好", "")...)
	frames = append(frames, r227wBlockFrames(1, "世界!", `{"type":"web_search_result_location","url":"https://example.com/src","title":"Src","cited_text":"世界","encrypted_index":"enc_1"}`)...)
	frames = append(frames, r227wTailFrames()...)

	content, anns := r227wAnthropicSSEToChatStream(t, frames)
	if content != "你好世界!" {
		t.Fatalf("accumulated chat stream content = %q, want 你好世界!", content)
	}
	if len(anns) != 1 {
		t.Fatalf("expected 1 stream annotation, got %d: %+v", len(anns), anns)
	}
	a := anns[0]
	if a.Start != 2 || a.End != 4 {
		t.Errorf("annotation range = [%d,%d), want message-wide [2,4)", a.Start, a.End)
	}
	if s, ok := sliceRunes(content, a.Start, a.End); !ok || s != "世界" {
		t.Errorf("content[%d:%d] = %q (ok=%v), want 世界", a.Start, a.End, s, ok)
	}
	if a.URL != "https://example.com/src" || a.CitedText != "世界" {
		t.Errorf("annotation payload wrong: %+v", a)
	}
}

func TestR227WChatStreamCitationOffsetsThirdBlockMultibyte(t *testing.T) {
	frames := r227wTextFrames()
	frames = append(frames, r227wBlockFrames(0, "前言A ", "")...)
	frames = append(frames, r227wBlockFrames(1, "中段B ", "")...)
	frames = append(frames, r227wBlockFrames(2, "引用目标句，完", `{"type":"web_search_result_location","url":"https://example.com/t3","title":"T3","cited_text":"目标句","encrypted_index":"enc_3"}`)...)
	frames = append(frames, r227wTailFrames()...)

	content, anns := r227wAnthropicSSEToChatStream(t, frames)
	if content != "前言A 中段B 引用目标句，完" {
		t.Fatalf("accumulated content = %q", content)
	}
	if len(anns) != 1 {
		t.Fatalf("expected 1 annotation, got %d: %+v", len(anns), anns)
	}
	a := anns[0]
	wantStart := len([]rune("前言A 中段B 引用"))
	if a.Start != wantStart || a.End != wantStart+3 {
		t.Errorf("third block range = [%d,%d), want [%d,%d)", a.Start, a.End, wantStart, wantStart+3)
	}
	if s, ok := sliceRunes(content, a.Start, a.End); !ok || s != "目标句" {
		t.Errorf("content[%d:%d] = %q (ok=%v), want 目标句", a.Start, a.End, s, ok)
	}
}

func TestR227WPositiveChatStreamFirstBlockCitationUnchanged(t *testing.T) {
	frames := r227wTextFrames()
	frames = append(frames, r227wBlockFrames(0, "你好世界!", `{"type":"web_search_result_location","url":"https://example.com/first","title":"F","cited_text":"世界","encrypted_index":"enc_f"}`)...)
	frames = append(frames, r227wTailFrames()...)
	content, anns := r227wAnthropicSSEToChatStream(t, frames)
	if content != "你好世界!" || len(anns) != 1 {
		t.Fatalf("first block positive control failed: content=%q anns=%+v", content, anns)
	}
	a := anns[0]
	if a.Start != 2 || a.End != 4 {
		t.Errorf("first block citation range = [%d,%d), want [2,4)", a.Start, a.End)
	}
	if a.Index == nil || *a.Index != 0 {
		t.Errorf("first annotation index should be 0, got %+v", a.Index)
	}
}

func TestR227WPositiveChatStreamAnnotationIndexMonotonicAcrossBlocks(t *testing.T) {
	frames := r227wTextFrames()
	frames = append(frames, r227wBlockFrames(0, "甲乙丙", `{"type":"web_search_result_location","url":"https://example.com/a","title":"A","cited_text":"甲","encrypted_index":"enc_a"}`)...)
	frames = append(frames, r227wBlockFrames(1, "丁戊己", `{"type":"web_search_result_location","url":"https://example.com/b","title":"B","cited_text":"己","encrypted_index":"enc_b"}`)...)
	frames = append(frames, r227wTailFrames()...)
	content, anns := r227wAnthropicSSEToChatStream(t, frames)
	if content != "甲乙丙丁戊己" {
		t.Fatalf("content = %q", content)
	}
	if len(anns) != 2 {
		t.Fatalf("expected 2 annotations, got %d: %+v", len(anns), anns)
	}
	if anns[0].Index == nil || anns[1].Index == nil || *anns[0].Index != 0 || *anns[1].Index != 1 {
		t.Errorf("annotation message-wide index must be 0 then 1, got %+v %+v", anns[0].Index, anns[1].Index)
	}
	if anns[0].URL != "https://example.com/a" || anns[1].URL != "https://example.com/b" {
		t.Errorf("annotation URLs/order changed: %+v", anns)
	}
	if anns[0].CitedText != "甲" || anns[1].CitedText != "己" {
		t.Errorf("annotation cited_text changed: %+v", anns)
	}
}
