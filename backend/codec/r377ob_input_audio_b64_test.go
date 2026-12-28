package codec_test

// Placement: backend/codec/r377ob_input_audio_b64_test.go
// Package: codec_test (external)
//
// W41 Lane B：responses 入站 input_audio 的 base64 载荷此前不归一。
// IR 的 Media.Data 约定标准 base64：chat 入站（normalizeInlineBase64，
// r296va 锁定）与 gemini 入站（canonicalB64）都已把 MIME 折行空白 /
// URL-safe 字母表归一成 StdEncoding，responses 音频（嵌套 input_audio.data
// 与扁平 audio_url data URI 载荷）此前独缺——客户端发非标准 base64 音频，
// 跨族出站原样透传：Gemini inlineData.data / Chat input_audio.data 收到
// 带 -/_/空白的串，上游 400 或官方 SDK 校验失败（wire 形状损坏）。
// 以下钉住：两形态入站归一、跨族出站载荷标准且字节保真；对照组
// （标准 base64 / 远程链接 / 非 base64 原文）不被改写。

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

// r377obRawAudio 是夹具音频字节：含 0xfb/0xff 等高位字节，URL-safe 编码
// 必出 -/_，标准编码必出 +/，两种字母表不可混淆。
var r377obRawAudio = []byte{0x52, 0x49, 0x46, 0x46, 0xfb, 0xff, 0xef, 0x99, 0x88, 0x77, 0x01, 0x02}

func r377obDecodeResponsesPart(t *testing.T, part string) *ir.Request {
	t.Helper()
	body := `{"model":"gpt-4o-audio-preview","input":[{"type":"message","role":"user","content":[` + part + `]}]}`
	ic, ok := codec.Inbound(codec.ProtocolResponses)
	if !ok {
		t.Fatal("responses inbound missing")
	}
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("DecodeRequest responses: %v", err)
	}
	return req
}

func r377obAudioMedia(t *testing.T, req *ir.Request) *ir.Media {
	t.Helper()
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.Type == ir.BlockAudio && b.Media != nil {
				return b.Media
			}
		}
	}
	t.Fatalf("no audio block decoded: %+v", req.Messages)
	return nil
}

func r377obIsCanonicalStdB64(s string) bool {
	if s == "" || strings.ContainsAny(s, " \t\r\n-_") {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(s)
	return err == nil && base64.StdEncoding.EncodeToString(raw) == s
}

func r377obEncodeLossy(t *testing.T, proto string, req *ir.Request) map[string]any {
	t.Helper()
	oc, ok := codec.Outbound(proto)
	if !ok {
		t.Fatalf("outbound %s missing", proto)
	}
	le, ok := oc.(codec.LossyEncoder)
	if !ok {
		t.Fatalf("outbound %s not LossyEncoder", proto)
	}
	body, _, err := le.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy %s: %v", proto, err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("unmarshal %s wire: %v", proto, err)
	}
	return m
}

func r377obGeminiInlineData(t *testing.T, m map[string]any) string {
	t.Helper()
	for _, c := range m["contents"].([]any) {
		for _, p := range c.(map[string]any)["parts"].([]any) {
			if inl, ok := p.(map[string]any)["inlineData"].(map[string]any); ok {
				return inl["data"].(string)
			}
		}
	}
	t.Fatalf("gemini wire has no inlineData: %v", m)
	return ""
}

func r377obChatAudioData(t *testing.T, m map[string]any) string {
	t.Helper()
	for _, msg := range m["messages"].([]any) {
		content, ok := msg.(map[string]any)["content"].([]any)
		if !ok {
			continue
		}
		for _, p := range content {
			if ia, ok := p.(map[string]any)["input_audio"].(map[string]any); ok {
				return ia["data"].(string)
			}
		}
	}
	t.Fatalf("chat wire has no input_audio: %v", m)
	return ""
}

// 嵌套 input_audio.data 带 MIME 折行空白：入站归一，跨族出站标准且字节保真。
func TestR377OBNestedAudioFoldedNormalized(t *testing.T) {
	std := base64.StdEncoding.EncodeToString(r377obRawAudio)
	folded := std[:6] + "\r\n" + std[6:12] + "\n  " + std[12:]
	part, _ := json.Marshal(map[string]any{
		"type": "input_audio", "input_audio": map[string]any{"data": folded, "format": "wav"},
	})
	req := r377obDecodeResponsesPart(t, string(part))
	media := r377obAudioMedia(t, req)
	if media.Data != std {
		t.Errorf("IR Media.Data = %q, want canonical %q", media.Data, std)
	}
	if media.MediaType != "audio/wav" {
		t.Errorf("MediaType = %q, want audio/wav", media.MediaType)
	}
	gem := r377obEncodeLossy(t, codec.ProtocolGemini, req)
	got := r377obGeminiInlineData(t, gem)
	if !r377obIsCanonicalStdB64(got) || got != std {
		t.Errorf("gemini inlineData.data = %q, want canonical %q", got, std)
	}
	raw, err := base64.StdEncoding.DecodeString(got)
	if err != nil || string(raw) != string(r377obRawAudio) {
		t.Errorf("gemini payload bytes corrupted: %v", err)
	}
	chat := r377obEncodeLossy(t, codec.ProtocolChatCompletions, req)
	if got := r377obChatAudioData(t, chat); got != std {
		t.Errorf("chat input_audio.data = %q, want canonical %q", got, std)
	}
}

// 嵌套 input_audio.data 为 URL-safe 无填充字母表：归一成标准填充编码。
func TestR377OBNestedAudioURLSafeNormalized(t *testing.T) {
	urlB64 := base64.RawURLEncoding.EncodeToString(r377obRawAudio)
	if !strings.ContainsAny(urlB64, "-_") {
		t.Fatalf("fixture url-safe base64 lacks -/_: %s", urlB64)
	}
	want := base64.StdEncoding.EncodeToString(r377obRawAudio)
	part, _ := json.Marshal(map[string]any{
		"type": "input_audio", "input_audio": map[string]any{"data": urlB64, "format": "mp3"},
	})
	req := r377obDecodeResponsesPart(t, string(part))
	if media := r377obAudioMedia(t, req); media.Data != want {
		t.Errorf("IR Media.Data = %q, want canonical %q", media.Data, want)
	}
	gem := r377obEncodeLossy(t, codec.ProtocolGemini, req)
	if got := r377obGeminiInlineData(t, gem); got != want {
		t.Errorf("gemini inlineData.data = %q, want canonical %q", got, want)
	}
}

// 扁平 audio_url data URI 载荷折行：与嵌套同口径归一，format 对象语义不变。
func TestR377OBFlatAudioDataURLNormalized(t *testing.T) {
	std := base64.StdEncoding.EncodeToString(r377obRawAudio)
	folded := std[:8] + "\n" + std[8:]
	part, _ := json.Marshal(map[string]any{
		"type": "input_audio", "audio_url": "data:audio/wav;base64," + folded,
		"format": map[string]any{"type": "audio/wav"},
	})
	req := r377obDecodeResponsesPart(t, string(part))
	media := r377obAudioMedia(t, req)
	if media.Data != std || media.MediaType != "audio/wav" {
		t.Errorf("flat audio IR = %+v, want canonical data %q mime audio/wav", media, std)
	}
	gem := r377obEncodeLossy(t, codec.ProtocolGemini, req)
	if got := r377obGeminiInlineData(t, gem); got != std {
		t.Errorf("gemini inlineData.data = %q, want canonical %q", got, std)
	}
}

// 对照组：标准 base64 逐字不变；远程链接留 URL 不进 Data；非 base64 原文
// 保留不静默清空（交由编码侧既有降级路径）。
func TestR377OBControlCanonicalAndNonB64Unchanged(t *testing.T) {
	std := base64.StdEncoding.EncodeToString(r377obRawAudio)
	part, _ := json.Marshal(map[string]any{
		"type": "input_audio", "input_audio": map[string]any{"data": std, "format": "wav"},
	})
	req := r377obDecodeResponsesPart(t, string(part))
	if media := r377obAudioMedia(t, req); media.Data != std {
		t.Errorf("canonical audio changed: %q", media.Data)
	}
	gem := r377obEncodeLossy(t, codec.ProtocolGemini, req)
	if got := r377obGeminiInlineData(t, gem); got != std {
		t.Errorf("canonical gemini payload changed: %q", got)
	}

	flatURL := `{"type":"input_audio","audio_url":"https://example.com/clip.wav"}`
	reqURL := r377obDecodeResponsesPart(t, flatURL)
	mURL := r377obAudioMedia(t, reqURL)
	if mURL.URL != "https://example.com/clip.wav" || mURL.Data != "" {
		t.Errorf("remote audio_url changed: %+v", mURL)
	}

	notB64 := "this-is-not-base64!!!"
	partRaw, _ := json.Marshal(map[string]any{
		"type": "input_audio", "input_audio": map[string]any{"data": notB64, "format": "wav"},
	})
	reqRaw := r377obDecodeResponsesPart(t, string(partRaw))
	if media := r377obAudioMedia(t, reqRaw); media.Data != notB64 {
		t.Errorf("non-base64 payload must be preserved, got %q", media.Data)
	}
}
