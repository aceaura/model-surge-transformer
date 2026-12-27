package chatcompletions_test

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
)

type r220WireCitationOut struct {
	URLCitation *struct {
		URL        string `json:"url"`
		StartIndex int    `json:"start_index"`
		EndIndex   int    `json:"end_index"`
		CitedText  string `json:"cited_text"`
	} `json:"url_citation"`
}

func TestR220ChatMultiPartCitationOffsetsPreserved(t *testing.T) {
	// Concatenated text is "AlphaBetaGamma" (len 15): "Alpha"=[0,5), "Beta"=[5,9), "Gamma"=[9,14).
	body := `{"id":"c1","object":"chat.completion","created":1700000000,"model":"gpt-4o","choices":[{"index":0,"message":{
      "role":"assistant",
      "content":[{"type":"text","text":"Alpha"},{"type":"text","text":"Beta"},{"type":"text","text":"Gamma"}],
      "annotations":[
        {"type":"url_citation","url_citation":{"url":"https://a.example/1","title":"A","start_index":0,"end_index":5}},
        {"type":"url_citation","url_citation":{"url":"https://a.example/2","title":"B","start_index":5,"end_index":9}},
        {"type":"url_citation","url_citation":{"url":"https://a.example/3","title":"C","start_index":9,"end_index":14,"cited_text":"Gamma"}},
        {"type":"url_citation","url_citation":{"url":"https://a.example/4","title":"rangeless"}}
      ]},"finish_reason":"stop"}]}`

	oc, ok := codec.Outbound("chat_completions")
	if !ok {
		t.Fatal("chat outbound missing")
	}
	resp, notes, err := oc.(codec.LossyResponseDecoder).DecodeResponseLossy([]byte(body))
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v notes=%v", notes, err)
	}
	if len(resp.Content) != 3 {
		t.Fatalf("want 3 text blocks, got %d", len(resp.Content))
	}
	// IR citations must carry block-local coordinates on the block containing them.
	if len(resp.Content[0].Citations) != 1 || resp.Content[0].Citations[0].Start != 0 || resp.Content[0].Citations[0].End != 5 {
		t.Errorf("block 0 citations wrong: %+v", resp.Content[0].Citations)
	}
	if len(resp.Content[1].Citations) != 1 || resp.Content[1].Citations[0].Start != 0 || resp.Content[1].Citations[0].End != 4 {
		t.Errorf("block 1 citations wrong: %+v", resp.Content[1].Citations)
	}

	raw, err := chatcompletions.EncodeResponse(resp)
	if err != nil {
		t.Fatalf("EncodeResponse: %v", err)
	}
	var w struct {
		Choices []struct {
			Message struct {
				Content     string                `json:"content"`
				Annotations []r220WireCitationOut `json:"annotations"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &w); err != nil {
		t.Fatal(err)
	}
	msg := w.Choices[0].Message
	if msg.Content != "AlphaBetaGamma" {
		t.Fatalf("content = %q", msg.Content)
	}
	if len(msg.Annotations) != 4 {
		t.Fatalf("want 4 annotations, got %d: %s", len(msg.Annotations), raw)
	}
	wantRanges := [][2]int{{0, 5}, {5, 9}, {9, 14}, {0, 0}}
	for i, wr := range wantRanges {
		uc := msg.Annotations[i].URLCitation
		if uc == nil {
			t.Fatalf("annotation[%d] missing url_citation: %s", i, raw)
		}
		if uc.StartIndex != wr[0] || uc.EndIndex != wr[1] {
			t.Errorf("annotation[%d] range = [%d,%d), want [%d,%d)\nbody: %s", i, uc.StartIndex, uc.EndIndex, wr[0], wr[1], raw)
		}
	}
	if got := msg.Annotations[0].URLCitation.CitedText; got != "Alpha" {
		t.Errorf("annotation[0] cited_text = %q, want %q", got, "Alpha")
	}
	if got := msg.Annotations[1].URLCitation.CitedText; got != "Beta" {
		t.Errorf("annotation[1] cited_text = %q, want %q", got, "Beta")
	}
	if got := msg.Annotations[2].URLCitation.CitedText; got != "Gamma" {
		t.Errorf("annotation[2] cited_text = %q, want %q", got, "Gamma")
	}
}
