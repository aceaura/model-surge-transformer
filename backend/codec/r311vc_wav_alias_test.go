package codec_test

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// WAV 的常见别名 audio/x-wav（Apache 按此伺服 .wav，mime-db source:apache）与
// audio/vnd.wave（IANA 注册别名）此前不被 SniffMediaType 归一，三个音频白名单
// 都只列规范名 audio/wav，于是本可原生送达的 WAV 被降级成文本占位。

func r311vcWavClip() string {
	return base64.StdEncoding.EncodeToString([]byte("RIFF0000WAVEfmt "))
}

// r311vcGeminiTo 把带 inlineData 音频（指定 mimeType）的 gemini 请求解码进 IR，
// 再编码到 target，返回请求体与有损注记。
func r311vcGeminiTo(t *testing.T, mimeType, target string) ([]byte, []string) {
	t.Helper()
	body := `{"generationConfig":{"maxOutputTokens":256},"contents":[{"role":"user","parts":[` +
		`{"text":"listen"},{"inlineData":{"mimeType":"` + mimeType + `","data":"` + r311vcWavClip() + `"}}]}]}`
	ic, ok := codec.Inbound("gemini")
	if !ok {
		t.Fatal("gemini inbound not registered")
	}
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("gemini DecodeRequest: %v", err)
	}
	req.Model = "user-model"
	oc, ok := codec.Outbound(target)
	if !ok {
		t.Fatalf("%s outbound not registered", target)
	}
	le, ok := oc.(codec.LossyEncoder)
	if !ok {
		t.Fatalf("%s outbound must implement LossyEncoder", target)
	}
	out, notes, err := le.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("%s EncodeRequestLossy: %v", target, err)
	}
	return out, notes
}

// 别名归一：audio/x-wav 与 audio/vnd.wave 都归到规范 audio/wav（含大小写/参数）。
func TestR311VCWavAliasSniffCanonical(t *testing.T) {
	cases := []struct{ in, want string }{
		{"audio/x-wav", "audio/wav"},
		{"audio/vnd.wave", "audio/wav"},
		{"Audio/X-WAV; charset=binary", "audio/wav"},
		{"audio/wav", "audio/wav"},
	}
	for _, tc := range cases {
		if got := codec.SniffMediaType(&ir.Media{MediaType: tc.in}); got != tc.want {
			t.Errorf("SniffMediaType(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// chat 出站：x-wav 音频须编成 input_audio format=wav，而非降级文本。
func TestR311VCWavAliasChatOutboundDeliversAudio(t *testing.T) {
	out, notes := r311vcGeminiTo(t, "audio/x-wav", "chat_completions")
	s := string(out)
	if !strings.Contains(s, `"type":"input_audio"`) || !strings.Contains(s, `"format":"wav"`) {
		t.Fatalf("chat 出站未把 x-wav 编成 input_audio wav（降级了）：%s", s)
	}
	for _, n := range notes {
		if strings.Contains(n, "unsupported media type") {
			t.Fatalf("x-wav 不该报不支持注记：%v", notes)
		}
	}
}

// gemini 出站：x-wav 音频须编成 inlineData mimeType=audio/wav（同族往返）。
func TestR311VCWavAliasGeminiOutboundDeliversAudio(t *testing.T) {
	out, _ := r311vcGeminiTo(t, "audio/x-wav", "gemini")
	s := string(out)
	if !strings.Contains(s, `"inlineData"`) || !strings.Contains(s, `"mimeType":"audio/wav"`) {
		t.Fatalf("gemini 出站未把 x-wav 归一成 inlineData audio/wav：%s", s)
	}
}

// responses 出站：x-wav 音频须编成 input_audio format=wav。
func TestR311VCWavAliasResponsesOutboundDeliversAudio(t *testing.T) {
	out, _ := r311vcGeminiTo(t, "audio/x-wav", "responses")
	s := string(out)
	if !strings.Contains(s, `"type":"input_audio"`) || !strings.Contains(s, `"format":"wav"`) {
		t.Fatalf("responses 出站未把 x-wav 编成 input_audio wav：%s", s)
	}
}

// 控制：规范 audio/wav 在修复前后都原生送达 chat。
func TestR311VCCanonicalWavStillDelivered(t *testing.T) {
	out, _ := r311vcGeminiTo(t, "audio/wav", "chat_completions")
	s := string(out)
	if !strings.Contains(s, `"type":"input_audio"`) || !strings.Contains(s, `"format":"wav"`) {
		t.Fatalf("规范 wav 应原生送达：%s", s)
	}
}

// 控制：真正不支持的音频（audio/amr）修复前后都降级文本并报注记。
func TestR311VCUnsupportedAudioStillDowngrades(t *testing.T) {
	out, notes := r311vcGeminiTo(t, "audio/amr", "chat_completions")
	if strings.Contains(string(out), `"type":"input_audio"`) {
		t.Fatalf("audio/amr 不该编成 input_audio：%s", out)
	}
	var found bool
	for _, n := range notes {
		if strings.Contains(n, "unsupported media type") {
			found = true
		}
	}
	if !found {
		t.Fatalf("audio/amr 降级应报不支持注记，实得 %v", notes)
	}
}
