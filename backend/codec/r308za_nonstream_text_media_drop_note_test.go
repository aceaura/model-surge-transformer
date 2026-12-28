// Placement: backend/codec/r308za_nonstream_text_media_drop_note_test.go
// Package clause: package codec_test
//
// Lane A（R308-W18）：Gemini 非流式响应文图同体 part 媒体静默丢弃漏报。
//
// 图像生成模型（gemini-2.5-flash-image 等）的收尾 part 可能既带 text 又带
// inlineData/fileData。非流式 DecodeResponseLossy 的 switch 里 text 分支先命中，
// 纯媒体分支不再执行——媒体仍按「响应方向不转发」丢弃，但修复前漏报
// droppedResponseMediaNote（流式 decodeParts 已修复，非流式独缺）。修复后与
// 纯媒体 part 同款报出，正文照常下发。
//
// 运行包：go test ./codec -run TestR308ZA
// 修复前：TestR308ZAGeminiNonStreamTextMediaPartReportsDrop 与
// TestR308ZAGeminiNonStreamTextFilePartReportsDrop 因运行时断言失败 FAIL；
// 其余对照 PASS。修复后全部 PASS。
package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// r308zaPNG 是真实 1x1 透明 PNG 的 base64（官方 inlineData.data 形状）。
const r308zaPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

// r308zaResponse 组装官方形状 Gemini 非流式响应体。
func r308zaResponse(t *testing.T, parts []map[string]any) []byte {
	t.Helper()
	obj := map[string]any{
		"candidates": []map[string]any{
			{
				"index":        0,
				"content":      map[string]any{"role": "model", "parts": parts},
				"finishReason": "STOP",
			},
		},
		"modelVersion": "gemini-2.5-flash-image",
		"responseId":   "resp-R308ZA",
		"usageMetadata": map[string]any{
			"promptTokenCount":     10,
			"candidatesTokenCount": 5,
			"totalTokenCount":      15,
		},
	}
	b, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// r308zaDecode 走非流式 DecodeResponseLossy，返回正文与有损注记。
func r308zaDecode(t *testing.T, body []byte) (string, []string) {
	t.Helper()
	oc, ok := codec.Outbound(codec.ProtocolGemini)
	if !ok {
		t.Fatal("gemini outbound missing")
	}
	lrd, ok := oc.(codec.LossyResponseDecoder)
	if !ok {
		t.Fatal("gemini outbound is not LossyResponseDecoder")
	}
	resp, notes, err := lrd.DecodeResponseLossy(body)
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	var sb strings.Builder
	for _, b := range resp.Content {
		if b.Type == ir.BlockText {
			sb.WriteString(b.Text)
		}
	}
	return sb.String(), notes
}

func r308zaHasMediaDrop(notes []string) bool {
	for _, n := range notes {
		if strings.Contains(n, "dropped a image/png part from the response") {
			return true
		}
	}
	return false
}

// TestR308ZAGeminiNonStreamTextMediaPartReportsDrop 是核心失败断言：同一 part
// 既带 text 又带 inlineData，text 分支先命中、纯媒体分支不再执行，媒体被丢但
// 修复前漏报 droppedResponseMediaNote（FAIL）；修复后同款报出（PASS），正文照常。
func TestR308ZAGeminiNonStreamTextMediaPartReportsDrop(t *testing.T) {
	body := r308zaResponse(t, []map[string]any{
		{
			"text":       "Here is the picture you asked for.",
			"inlineData": map[string]any{"mimeType": "image/png", "data": r308zaPNG},
		},
	})
	text, notes := r308zaDecode(t, body)
	if text != "Here is the picture you asked for." {
		t.Errorf("text of a text+media part = %q, want it delivered", text)
	}
	if !r308zaHasMediaDrop(notes) {
		t.Errorf("text+media part dropped media silently (no loss note); notes=%v", notes)
	}
}

// TestR308ZAGeminiNonStreamTextFilePartReportsDrop 是 fileData 同款失败断言：
// text+fileData part 修复前漏报媒体丢弃注记（FAIL），修复后报出（PASS）。
func TestR308ZAGeminiNonStreamTextFilePartReportsDrop(t *testing.T) {
	body := r308zaResponse(t, []map[string]any{
		{
			"text": "Generated clip attached.",
			"fileData": map[string]any{
				"mimeType": "image/png",
				"fileUri":  "https://generativelanguage.googleapis.com/v1beta/files/r308za-clip",
			},
		},
	})
	text, notes := r308zaDecode(t, body)
	if text != "Generated clip attached." {
		t.Errorf("text of a text+file part = %q, want it delivered", text)
	}
	if !r308zaHasMediaDrop(notes) {
		t.Errorf("text+file part dropped media silently (no loss note); notes=%v", notes)
	}
}

// TestR308ZAGeminiNonStreamMediaOnlyPartReportsDrop 是对照：纯媒体 part 修复
// 前后都报媒体丢弃注记（PASS）。
func TestR308ZAGeminiNonStreamMediaOnlyPartReportsDrop(t *testing.T) {
	body := r308zaResponse(t, []map[string]any{
		{"inlineData": map[string]any{"mimeType": "image/png", "data": r308zaPNG}},
	})
	_, notes := r308zaDecode(t, body)
	if !r308zaHasMediaDrop(notes) {
		t.Errorf("media-only part must report media drop; notes=%v", notes)
	}
}

// TestR308ZAGeminiNonStreamTextOnlyPartNoMediaNote 是对照：纯文本 part 不产
// 媒体丢弃注记（PASS）。
func TestR308ZAGeminiNonStreamTextOnlyPartNoMediaNote(t *testing.T) {
	body := r308zaResponse(t, []map[string]any{{"text": "Just a plain text answer."}})
	text, notes := r308zaDecode(t, body)
	if text != "Just a plain text answer." {
		t.Errorf("text-only part text = %q, want just text", text)
	}
	if r308zaHasMediaDrop(notes) {
		t.Errorf("text-only part must not report a media drop; notes=%v", notes)
	}
}
