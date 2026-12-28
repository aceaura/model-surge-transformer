package codec_test

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r302xaPNG() string {
	return base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\n fake-image-bytes"))
}

// r302xaChunk 组装一帧官方形状的 Gemini alt=sse 流 chunk（无 event 行）。
func r302xaChunk(parts []map[string]any) string {
	chunk := map[string]any{
		"candidates": []map[string]any{
			{
				"index":        0,
				"content":      map[string]any{"role": "model", "parts": parts},
				"finishReason": "STOP",
			},
		},
		"modelVersion": "gemini-2.5-flash-image",
		"responseId":   "resp-R302XA",
		"usageMetadata": map[string]any{
			"promptTokenCount":     10,
			"candidatesTokenCount": 5,
			"totalTokenCount":      15,
		},
	}
	b, err := json.Marshal(chunk)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// r302xaRunGeminiStream 喂一帧并收尾，返回 IR 事件与解码器有损注记。
func r302xaRunGeminiStream(t *testing.T, chunk string) ([]ir.Event, []string) {
	t.Helper()
	oc, ok := codec.Outbound("gemini")
	if !ok {
		t.Fatal("gemini outbound missing")
	}
	dec := oc.NewStreamDecoder()
	evs, err := dec.Feed("", chunk)
	if err != nil {
		t.Fatalf("gemini stream Feed: %v (%s)", err, chunk)
	}
	evs = append(evs, dec.Finish()...)
	var notes []string
	if sn, ok := dec.(codec.StreamNotes); ok {
		notes = sn.Notes()
	}
	return evs, notes
}

func r302xaHasMediaDrop(notes []string) bool {
	for _, n := range notes {
		if strings.Contains(n, "dropped a image/png part from the response") {
			return true
		}
	}
	return false
}

func r302xaText(evs []ir.Event) string {
	var sb strings.Builder
	for _, ev := range evs {
		if ev.Type == ir.EvTextDelta {
			sb.WriteString(ev.Text)
		}
	}
	return sb.String()
}

// TestR302XAGeminiTextMediaPartReportsDrop 是核心失败断言：同一 part 既带
// text 又带 inlineData 时，text 分支先命中、纯媒体分支不再执行，媒体仍按响应
// 方向丢弃，但修复前漏报 droppedResponseMediaNote（FAIL）；修复后与纯媒体 part
// 同款报出（PASS）。文本本身照常下发。
func TestR302XAGeminiTextMediaPartReportsDrop(t *testing.T) {
	chunk := r302xaChunk([]map[string]any{
		{
			"text": "Here is the picture.",
			"inlineData": map[string]any{
				"mimeType": "image/png",
				"data":     r302xaPNG(),
			},
		},
	})
	evs, notes := r302xaRunGeminiStream(t, chunk)
	if got := r302xaText(evs); got != "Here is the picture." {
		t.Errorf("text of a text+media part = %q, want it delivered", got)
	}
	if !r302xaHasMediaDrop(notes) {
		t.Errorf("text+media part dropped media silently (no loss note); notes=%v", notes)
	}
}

// TestR302XAGeminiMediaOnlyPartReportsDrop 是对照：纯媒体 part 修复前后都报
// 媒体丢弃注记（PASS）。
func TestR302XAGeminiMediaOnlyPartReportsDrop(t *testing.T) {
	chunk := r302xaChunk([]map[string]any{
		{"inlineData": map[string]any{"mimeType": "image/png", "data": r302xaPNG()}},
	})
	_, notes := r302xaRunGeminiStream(t, chunk)
	if !r302xaHasMediaDrop(notes) {
		t.Errorf("media-only part must report media drop; notes=%v", notes)
	}
}

// TestR302XAGeminiTextOnlyPartNoMediaNote 是对照：纯文本 part 不产媒体丢弃
// 注记（PASS）。
func TestR302XAGeminiTextOnlyPartNoMediaNote(t *testing.T) {
	chunk := r302xaChunk([]map[string]any{{"text": "just text"}})
	evs, notes := r302xaRunGeminiStream(t, chunk)
	if got := r302xaText(evs); got != "just text" {
		t.Errorf("text-only part text = %q, want just text", got)
	}
	if r302xaHasMediaDrop(notes) {
		t.Errorf("text-only part must not report a media drop; notes=%v", notes)
	}
}
