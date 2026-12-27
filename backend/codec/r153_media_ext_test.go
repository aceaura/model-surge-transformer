package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	transformer "github.com/aceaura/model-surge-transformer/backend"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR153SniffVideoAudioExtensionsAndYouTube(t *testing.T) {
	cases := map[string]string{
		"https://storage.example.com/clips/demo.mp4":                  "video/mp4",
		"https://storage.example.com/clips/demo.mp4?sig=a.b&x=1#frag": "video/mp4",
		"https://storage.example.com/clips/demo.webm":                 "video/webm",
		"https://storage.example.com/clips/demo.mov":                  "video/mov",
		"https://www.youtube.com/watch?v=abc123":                      "video/mp4",
		"https://youtu.be/abc123":                                     "video/mp4",
	}
	for u, want := range cases {
		got := codec.SniffMediaType(&ir.Media{URL: u})
		if got != want {
			t.Errorf("SniffMediaType(%q) = %q, want %q", u, got, want)
		}
	}
	// 显式 MediaType 优先
	if got := codec.SniffMediaType(&ir.Media{URL: "https://x/demo.mp4", MediaType: "application/pdf"}); got != "application/pdf" {
		t.Fatalf("explicit MediaType overridden: %q", got)
	}

	// 端到端：无 mimeType 的 YouTube 与 .mp4 fileData 在 Gemini→Gemini 同族回放中原生保留且零降级注记。
	tf, err := transformer.New()
	if err != nil {
		t.Fatal(err)
	}
	src := `{"contents":[{"role":"user","parts":[{"text":"summarize"},{"fileData":{"fileUri":"https://www.youtube.com/watch?v=abc123"}},{"fileData":{"fileUri":"https://storage.example.com/clips/demo.mp4"}}]}]}`
	dec, err := tf.DecodeRequest("gemini", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	enc, err := tf.EncodeRequestFrom("gemini", dec.Request, transformer.Target{Protocol: "gemini", NativeModel: "gemini-2.5-flash"})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(enc.Body, &m); err != nil {
		t.Fatal(err)
	}
	s := string(enc.Body)
	if strings.Contains(s, "attachment omitted") {
		t.Fatalf("media downgraded to text placeholder: %s notes=%+v", s, enc.Diagnostics)
	}
	if len(enc.Diagnostics) != 0 {
		t.Fatalf("expected zero diagnostics for native fileData pass-through, got %+v", enc.Diagnostics)
	}
	parts := m["contents"].([]any)[0].(map[string]any)["parts"].([]any)
	fdCount := 0
	for _, p := range parts {
		pm := p.(map[string]any)
		if fd, ok := pm["fileData"].(map[string]any); ok {
			fdCount++
			if fd["mimeType"] != "video/mp4" {
				t.Fatalf("expected mimeType video/mp4, got %v", fd["mimeType"])
			}
		}
	}
	if fdCount != 2 {
		t.Fatalf("expected 2 fileData parts, got %d: %s", fdCount, s)
	}
}
