package chatcompletions

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestStreamCitationsCarryMonotonicIndexAndRoundTrip(t *testing.T) {
	enc := newStreamEncoder()
	mustEnc := func(ev ir.Event) [][]byte {
		t.Helper()
		fs, err := enc.Encode(ev)
		if err != nil {
			t.Fatalf("Encode: %v", err)
		}
		return fs
	}
	mustEnc(ir.Event{Type: ir.EvMessageStart, MessageID: "c1"})
	mustEnc(ir.Event{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockText}})
	ft := mustEnc(ir.Event{Type: ir.EvTextDelta, Index: 0, Text: "Hello world weather"})
	f1 := mustEnc(ir.Event{Type: ir.EvCitation, Index: 0, Citations: []ir.Citation{
		{URL: "https://a.test", Title: "A", Start: 0, End: 5, CitedText: "Hello"},
	}})
	f2 := mustEnc(ir.Event{Type: ir.EvCitation, Index: 0, Citations: []ir.Citation{
		{URL: "https://b.test", Title: "B", Start: 6, End: 11, CitedText: "world"},
		{URL: "https://c.test", Title: "C", Start: 12, End: 19, CitedText: "weather"},
	}})
	if len(f1) != 1 || len(f2) != 1 {
		t.Fatalf("want 1 frame per citation batch, got %d and %d", len(f1), len(f2))
	}

	type annFrame struct {
		Choices []struct {
			Delta struct {
				Annotations []struct {
					Index *int `json:"index"`
				} `json:"annotations"`
			} `json:"delta"`
		} `json:"choices"`
	}
	var wantIdx [][]int
	var decodedEvents []ir.Event
	dec := newStreamDecoder()
	if _, err := dec.Feed("", strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(ft[0])), "data:"))); err != nil {
		t.Fatalf("feed text frame: %v", err)
	}
	for _, batch := range [][]byte{f1[0], f2[0]} {
		raw := strings.TrimSpace(string(batch))
		payload := strings.TrimSpace(strings.TrimPrefix(raw, "data:"))
		var af annFrame
		if err := json.Unmarshal([]byte(payload), &af); err != nil {
			t.Fatalf("unmarshal frame: %v", err)
		}
		var gotIdx []int
		for _, a := range af.Choices[0].Delta.Annotations {
			if a.Index == nil {
				t.Fatalf("stream annotation missing index: %s", raw)
			}
			gotIdx = append(gotIdx, *a.Index)
		}
		wantIdx = append(wantIdx, gotIdx)
		evs, err := dec.Feed("", payload)
		if err != nil {
			t.Fatalf("own decoder failed on annotated frame: %v", err)
		}
		decodedEvents = append(decodedEvents, evs...)
	}
	if len(wantIdx[0]) != 1 || wantIdx[0][0] != 0 ||
		len(wantIdx[1]) != 2 || wantIdx[1][0] != 1 || wantIdx[1][1] != 2 {
		t.Fatalf("unexpected annotation indices: %v", wantIdx)
	}

	var urls []string
	for _, ev := range decodedEvents {
		if ev.Type == ir.EvCitation {
			for _, c := range ev.Citations {
				urls = append(urls, c.URL)
			}
		}
	}
	if strings.Join(urls, ",") != "https://a.test,https://b.test,https://c.test" {
		t.Fatalf("own stream decoder lost citations on indexed delta.annotations: %v", urls)
	}
}

// 非流式 message.annotations 不携带 index 字段，保持官方消息模型形状。
func TestNonStreamAnnotationsHaveNoIndexKey(t *testing.T) {
	body, err := EncodeResponse(&ir.Response{
		Model: "gpt-test",
		Content: []ir.Block{{
			Type: ir.BlockText, Text: "Hello world",
			Citations: []ir.Citation{{URL: "https://a.test", Start: 0, End: 5}},
		}},
		StopReason: ir.StopEndTurn,
	})
	if err != nil {
		t.Fatalf("EncodeResponse: %v", err)
	}
	var m struct {
		Choices []struct {
			Message struct {
				Annotations []map[string]json.RawMessage `json:"annotations"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if len(m.Choices) != 1 || len(m.Choices[0].Message.Annotations) != 1 {
		t.Fatalf("want 1 annotation, got %s", body)
	}
	if _, has := m.Choices[0].Message.Annotations[0]["index"]; has {
		t.Fatalf("non-stream message.annotations must not contain index key: %s", body)
	}
}
