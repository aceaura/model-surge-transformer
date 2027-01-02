package codec_test

// Placement: backend/codec/responses_input_transformations_test.go
// Package: codec_test
//
// responses 响应对象在 moderation / prompt_cache_diagnostics / metadata 等回执之外
// 还携带 input_transformations（openai/types/responses/response.py:503，
// Optional[List[InputTransformation]]，"Reasoning inputs withheld from the model,
// in input order"）：逐条 {id, action:"removed", reason, type:"reasoning"} 记录被
// 上游扣留/移除的输入推理项（organization_mismatch / end_user_mismatch /
// model_mismatch / prefix_mismatch / turn_boundary）。客户端提交的推理项被移除时，
// 本回执是它得知「哪些推理上下文没喂进模型」的唯一凭证。IR 响应模型没有承载输入
// 处置回执的槽位（ir.Response 是扁平 []Block + 族专属回执）。基线 wireResponse 未
// 建模该键→json.Unmarshal 静默吞掉、零注记，与同结构其它回执都已建模带回的纪律不一致。
//
// 以下钉住 note-only 加性修复：非空数组经独立构造器 InputTransformationsDropNote
// 按条数报出（流式按响应级跨帧去重只记首次非空数组条数，非流式同判据规则 b），
// 正文与停因照常不受影响；null/缺省/空数组空壳不算真载荷（规则 a）；无回执的正常
// 响应不误报。

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

const (
	v3ItransMarker  = "dropped the input-transformations receipt"
	v3ItransOneSub  = "naming 1 withheld reasoning item(s)"
	v3ItransTwoSub  = "naming 2 withheld reasoning item(s)"
	v3ItransUsage   = `"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0},"output_tokens_details":{"reasoning_tokens":0}}`
	v3ItransOutput  = `"output":[{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Hi","annotations":[]}]}]`
	v3ItransSingle  = `{"id":"resp_V3Itrans","object":"response","created_at":1700000000,"model":"gpt-4o","status":"completed",` + v3ItransOutput + `,` + v3ItransUsage + `,"input_transformations":[{"id":"rs_1","action":"removed","reason":"organization_mismatch","type":"reasoning"}]}`
	v3ItransMulti   = `{"id":"resp_V3Itrans","object":"response","created_at":1700000000,"model":"gpt-4o","status":"completed",` + v3ItransOutput + `,` + v3ItransUsage + `,"input_transformations":[{"id":"rs_1","action":"removed","reason":"organization_mismatch","type":"reasoning"},{"id":"rs_2","action":"removed","reason":"turn_boundary","type":"reasoning"}]}`
	v3ItransEmpty   = `{"id":"resp_V3Itrans","object":"response","created_at":1700000000,"model":"gpt-4o","status":"completed",` + v3ItransOutput + `,` + v3ItransUsage + `,"input_transformations":[]}`
	v3ItransNull    = `{"id":"resp_V3Itrans","object":"response","created_at":1700000000,"model":"gpt-4o","status":"completed",` + v3ItransOutput + `,` + v3ItransUsage + `,"input_transformations":null}`
	v3ItransAbsent  = `{"id":"resp_V3Itrans","object":"response","created_at":1700000000,"model":"gpt-4o","status":"completed",` + v3ItransOutput + `,` + v3ItransUsage + `}`
	v3ItransCreated = `{"type":"response.created","response":{"id":"resp_V3Itrans","object":"response","created_at":1700000000,"model":"gpt-4o","status":"in_progress","output":[],"input_transformations":[{"id":"rs_1","action":"removed","reason":"organization_mismatch","type":"reasoning"}]}}`
	v3ItransDone    = `{"type":"response.completed","response":{"id":"resp_V3Itrans","object":"response","created_at":1700000000,"model":"gpt-4o","status":"completed",` + v3ItransOutput + `,` + v3ItransUsage + `,"input_transformations":[{"id":"rs_1","action":"removed","reason":"organization_mismatch","type":"reasoning"}]}}`
)

func v3ItransHasNote(notes []string, sub string) bool {
	for _, n := range notes {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

func v3ItransNonStream(t *testing.T, body string) (*ir.Response, []string) {
	t.Helper()
	oc, ok := codec.Outbound("responses")
	if !ok {
		t.Fatal("responses outbound missing")
	}
	ld, ok := oc.(codec.LossyResponseDecoder)
	if !ok {
		t.Fatal("responses outbound does not implement LossyResponseDecoder")
	}
	resp, notes, err := ld.DecodeResponseLossy([]byte(body))
	if err != nil {
		t.Fatalf("responses DecodeResponseLossy: %v", err)
	}
	return resp, notes
}

func v3ItransStreamNotes(t *testing.T, frames ...[2]string) []string {
	t.Helper()
	oc, ok := codec.Outbound("responses")
	if !ok {
		t.Fatal("responses outbound missing")
	}
	dec := oc.NewStreamDecoder()
	for _, f := range frames {
		if _, err := dec.Feed(f[0], f[1]); err != nil {
			t.Fatalf("responses stream Feed %q: %v", f[0], err)
		}
	}
	dec.Finish()
	sn, ok := dec.(codec.StreamNotes)
	if !ok {
		t.Fatal("responses stream decoder does not implement StreamNotes")
	}
	return sn.Notes()
}

// TestR515V3ResponsesInputTransformationsNonStream 非流式：真载荷按条数报出。
func TestR515V3ResponsesInputTransformationsNonStream(t *testing.T) {
	for _, tc := range []struct {
		name, body, sub string
	}{
		{"single", v3ItransSingle, v3ItransOneSub},
		{"multi", v3ItransMulti, v3ItransTwoSub},
	} {
		resp, notes := v3ItransNonStream(t, tc.body)
		if !v3ItransHasNote(notes, v3ItransMarker) || !v3ItransHasNote(notes, tc.sub) {
			t.Fatalf("%s: input-transformations note missing, notes=%v", tc.name, notes)
		}
		if resp.StopReason != ir.StopEndTurn {
			t.Fatalf("%s: stop reason changed to %q", tc.name, resp.StopReason)
		}
		if len(resp.Content) != 1 || resp.Content[0].Text != "Hi" {
			t.Fatalf("%s: content changed: %+v", tc.name, resp.Content)
		}
	}
}

// TestR515V3ResponsesInputTransformationsStream 流式：response.completed 携带回执同样报出（规则 b）。
func TestR515V3ResponsesInputTransformationsStream(t *testing.T) {
	notes := v3ItransStreamNotes(t, [2]string{"response.completed", v3ItransDone})
	if !v3ItransHasNote(notes, v3ItransMarker) || !v3ItransHasNote(notes, v3ItransOneSub) {
		t.Fatalf("stream input-transformations note missing, notes=%v", notes)
	}
}

// TestR515V3ResponsesInputTransformationsShells 空壳（空数组/null/缺省）不计（规则 a）。
func TestR515V3ResponsesInputTransformationsShells(t *testing.T) {
	for _, body := range []string{v3ItransEmpty, v3ItransNull, v3ItransAbsent} {
		resp, notes := v3ItransNonStream(t, body)
		if v3ItransHasNote(notes, v3ItransMarker) {
			t.Fatalf("empty shell reported: notes=%v body=%s", notes, body)
		}
		if resp.StopReason != ir.StopEndTurn {
			t.Fatalf("shell stop reason changed: %q", resp.StopReason)
		}
	}
}

// TestR515V3ResponsesInputTransformationsDedup 流式跨帧去重：created 与 completed
// 重发同一份回执只计首次条数，不翻倍。
func TestR515V3ResponsesInputTransformationsDedup(t *testing.T) {
	notes := v3ItransStreamNotes(t,
		[2]string{"response.created", v3ItransCreated},
		[2]string{"response.completed", v3ItransDone},
	)
	if !v3ItransHasNote(notes, v3ItransOneSub) {
		t.Fatalf("dedup note missing or wrong count, notes=%v", notes)
	}
	if v3ItransHasNote(notes, v3ItransTwoSub) {
		t.Fatalf("dedup doubled the count, notes=%v", notes)
	}
	n := 0
	for _, note := range notes {
		if strings.Contains(note, v3ItransMarker) {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("input-transformations note count = %d, want 1, notes=%v", n, notes)
	}
}
