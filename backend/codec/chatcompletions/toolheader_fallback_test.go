package chatcompletions

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestChatStreamToolInputWithoutBlockStartGetsHeader(t *testing.T) {
	se := newStreamEncoder()
	var all []string
	collect := func(fs [][]byte) {
		for _, f := range fs {
			all = append(all, string(f))
		}
	}
	for _, ev := range []ir.Event{
		{Type: ir.EvMessageStart, MessageID: "msg_1", Model: "m"},
		{Type: ir.EvToolInput, Index: 0, Text: `{"city":"SF"}`},
		{Type: ir.EvToolInput, Index: 0, Text: `,"k":2}`},
		{Type: ir.EvBlockStop, Index: 0},
		{Type: ir.EvMessageDelta, StopReason: ir.StopToolUse},
		{Type: ir.EvMessageStop},
	} {
		fs, err := se.Encode(ev)
		if err != nil {
			t.Fatal(err)
		}
		collect(fs)
	}
	collect(se.Finish())
	joined := strings.Join(all, "")
	if strings.Count(joined, `"id":"call_`) != 1 {
		// also count non call_ ids by decoding
	}
	idCount := 0
	var firstID, firstName string
	for _, line := range all {
		idx := strings.Index(line, `"tool_calls":`)
		if idx < 0 {
			continue
		}
		var w struct {
			Choices []struct {
				Delta struct {
					ToolCalls []struct {
						ID       string `json:"id"`
						Function struct {
							Name string `json:"name"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
		}
		data := strings.TrimSpace(strings.TrimPrefix(strings.Split(line, "\n")[0], "data:"))
		if err := json.Unmarshal([]byte(data), &w); err != nil {
			t.Fatalf("unmarshal frame %s: %v", data, err)
		}
		for _, c := range w.Choices {
			for _, tc := range c.Delta.ToolCalls {
				if tc.ID != "" {
					idCount++
					firstID = tc.ID
				}
				if tc.Function.Name != "" {
					if firstName == "" {
						firstName = tc.Function.Name
					}
				}
			}
		}
	}
	if idCount != 1 || firstID == "" {
		t.Fatalf("expected exactly 1 non-empty tool id across stream, got count=%d id=%q\n%s", idCount, firstID, joined)
	}
	if firstName == "" {
		t.Fatalf("expected non-empty tool name in orphan tool header\n%s", joined)
	}
}

func TestChatStreamToolBlockEmptyIDAndNameFallback(t *testing.T) {
	se := newStreamEncoder()
	var frames [][]byte
	for _, ev := range []ir.Event{
		{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "", Name: "get_weather"}}},
		{Type: ir.EvToolInput, Index: 0, Text: `{}`},
		{Type: ir.EvBlockStop, Index: 0},
		{Type: ir.EvBlockStart, Index: 1, Block: &ir.Block{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "", Name: ""}}},
		{Type: ir.EvToolInput, Index: 1, Text: `{}`},
		{Type: ir.EvBlockStop, Index: 1},
		{Type: ir.EvMessageStop},
	} {
		fs, err := se.Encode(ev)
		if err != nil {
			t.Fatal(err)
		}
		frames = append(frames, fs...)
	}
	type callInfo struct{ id, name string }
	byIdx := map[int]callInfo{}
	idCounts := map[int]int{}
	for _, f := range frames {
		s := string(f)
		i := strings.Index(s, `"tool_calls":`)
		if i < 0 {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(strings.Split(s, "\n")[0], "data:"))
		var w struct {
			Choices []struct {
				Delta struct {
					ToolCalls []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Function struct {
							Name string `json:"name"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(data), &w); err != nil {
			continue
		}
		for _, c := range w.Choices {
			for _, tc := range c.Delta.ToolCalls {
				info := byIdx[tc.Index]
				if tc.ID != "" {
					idCounts[tc.Index]++
					info.id = tc.ID
				}
				if tc.Function.Name != "" {
					info.name = tc.Function.Name
				}
				byIdx[tc.Index] = info
			}
		}
	}
	if byIdx[0].id == "" || byIdx[1].id == "" || byIdx[0].id == byIdx[1].id {
		t.Fatalf("ids must be non-empty and distinct: %+v", byIdx)
	}
	if byIdx[0].name != "get_weather" || byIdx[1].name != unknownToolName {
		t.Fatalf("names mismatch: %+v", byIdx)
	}
	if idCounts[0] != 1 || idCounts[1] != 1 {
		t.Fatalf("id resent across chunks: %v", idCounts)
	}
}

func TestChatEncodeResponseEmptyToolIDNameFallback(t *testing.T) {
	resp := &ir.Response{
		ID: "r1", Model: "m", StopReason: ir.StopToolUse,
		Content: []ir.Block{
			{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "", Name: "f", Input: `{"a":1}`}},
			{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "c2", Name: "", Input: `{broken`}},
		},
	}
	body, err := EncodeResponse(resp)
	if err != nil {
		t.Fatal(err)
	}
	var w struct {
		Choices []struct {
			Message struct {
				ToolCalls []struct {
					ID       string `json:"id"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &w); err != nil {
		t.Fatal(err)
	}
	tcs := w.Choices[0].Message.ToolCalls
	if len(tcs) != 2 {
		t.Fatalf("want 2 calls: %s", body)
	}
	if tcs[0].ID == "" || tcs[1].ID == "" {
		t.Errorf("missing id after fallback: %s", body)
	}
	if tcs[0].Function.Name != "f" || tcs[1].Function.Name != unknownToolName {
		t.Errorf("names mismatch: %s", body)
	}
	if tcs[1].Function.Arguments != `{broken` {
		t.Errorf("malformed arguments must stay verbatim: %s", body)
	}
}
