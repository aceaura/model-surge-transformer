package chatcompletions

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// OpenAI Chat 官方 AnnotationURLCitation 的 url/title/start_index/end_index 四键
// 均为必填（无标题时 title 为空字符串）。来源无标题（如 Gemini citationSources）
// 时不得因 omitempty 省略 "title" 键导致官方客户端模型拒绝整条响应。
func TestChatURLCitationAlwaysWritesRequiredTitleKey(t *testing.T) {
	resp := &ir.Response{
		ID:    "c1",
		Model: "gpt-4.1",
		Content: []ir.Block{{
			Type: ir.BlockText, Text: "rain expected",
			Citations: []ir.Citation{{URL: "https://example.com/rain"}},
		}},
	}
	body, err := EncodeResponse(resp)
	if err != nil {
		t.Fatalf("EncodeResponse: %v", err)
	}
	var w struct {
		Choices []struct {
			Message struct {
				Annotations []map[string]json.RawMessage `json:"annotations"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &w); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if len(w.Choices) != 1 || len(w.Choices[0].Message.Annotations) != 1 {
		t.Fatalf("annotations missing: %s", body)
	}
	ucRaw, ok := w.Choices[0].Message.Annotations[0]["url_citation"]
	if !ok {
		t.Fatalf("url_citation missing: %s", body)
	}
	var uc map[string]any
	if err := json.Unmarshal(ucRaw, &uc); err != nil {
		t.Fatalf("url_citation unmarshal: %v", err)
	}
	title, present := uc["title"]
	if !present || title != "" {
		t.Fatalf(`want required "title":"" in url_citation, got %s`, ucRaw)
	}
	for _, k := range []string{"url", "start_index", "end_index"} {
		if _, ok := uc[k]; !ok {
			t.Errorf("required key %q missing: %s", k, ucRaw)
		}
	}

	// 流式 EvCitation 分支共用同一结构体，同样必须写出 "title":""（且带空格分隔键名时亦匹配紧凑比较）。
	enc := newStreamEncoder()
	if _, err := enc.Encode(ir.Event{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockText}}); err != nil {
		t.Fatalf("stream block start: %v", err)
	}
	if _, err := enc.Encode(ir.Event{Type: ir.EvTextDelta, Index: 0, Text: "rain expected"}); err != nil {
		t.Fatalf("stream text: %v", err)
	}
	frames, err := enc.Encode(ir.Event{Type: ir.EvCitation, Index: 0, Citations: []ir.Citation{{URL: "https://example.com/rain"}}})
	if err != nil {
		t.Fatalf("stream citation: %v", err)
	}
	joined := bytes.Join(frames, nil)
	if !bytes.Contains(joined, []byte(`"title":""`)) {
		t.Fatalf(`stream citation frame missing "title":"": %s`, joined)
	}
}
