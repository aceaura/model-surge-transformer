package chatcompletions

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// 官方 ChatCompletion 与 ChatCompletionChunk 的 model 均为必填键；上游代理或
// 兼容端点未给 model/modelVersion 时，编码器不得因 omitempty 把 model 键删掉。
func TestChatResponseAlwaysWritesModelKey(t *testing.T) {
	body, err := EncodeResponse(&ir.Response{
		ID:      "c1",
		Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}},
	})
	if err != nil {
		t.Fatalf("EncodeResponse: %v", err)
	}
	assertTopModelKey(t, body)

	enc := newStreamEncoder()
	frames, err := enc.Encode(ir.Event{Type: ir.EvMessageStart})
	if err != nil {
		t.Fatalf("stream start: %v", err)
	}
	frames = append(frames, mustFrames(t, enc, ir.Event{Type: ir.EvTextDelta, Index: 0, Text: "hi"})...)
	frames = append(frames, mustFrames(t, enc, ir.Event{Type: ir.EvMessageStop, StopReason: ir.StopEndTurn})...)
	frames = append(frames, enc.Finish()...)
	for _, f := range frames {
		if bytes.Contains(f, []byte("data: [DONE]")) {
			continue
		}
		assertTopModelKey(t, f)
	}
}

func mustFrames(t *testing.T, enc *streamEncoder, ev ir.Event) [][]byte {
	t.Helper()
	fs, err := enc.Encode(ev)
	if err != nil {
		t.Fatalf("encode %v: %v", ev.Type, err)
	}
	return fs
}

func assertTopModelKey(t *testing.T, raw []byte) {
	t.Helper()
	trim := bytes.TrimSpace(raw)
	trim = bytes.TrimPrefix(trim, []byte("data:"))
	trim = bytes.TrimSpace(trim)
	var m map[string]any
	if err := json.Unmarshal(trim, &m); err != nil {
		t.Fatalf("unmarshal frame %q: %v", trim, err)
	}
	if _, ok := m["model"]; !ok {
		t.Fatalf("frame missing required model key: %s", trim)
	}
}
