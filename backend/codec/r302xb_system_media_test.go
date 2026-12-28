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

// r302xbPNG 是一段最小合法 PNG 头 base64（仅用于形状保真，非真实图像）。
func r302xbPNG() string {
	return base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\n fake-image-bytes"))
}

// r302xbGeminiReq 组装一份官方形状的 Gemini generateContent 请求，
// systemInstruction 带一个文本 part 与一个 inlineData 图片 part。
func r302xbGeminiReq(withImage bool) []byte {
	sysParts := []map[string]any{{"text": "be terse"}}
	if withImage {
		sysParts = append(sysParts, map[string]any{
			"inlineData": map[string]any{
				"mimeType":    "image/png",
				"data":        r302xbPNG(),
				"displayName": "ref.png",
			},
		})
	}
	req := map[string]any{
		"model": "gemini-2.5-pro",
		"systemInstruction": map[string]any{
			"role":  "system",
			"parts": sysParts,
		},
		"contents": []map[string]any{
			{"role": "user", "parts": []map[string]any{{"text": "hi"}}},
		},
	}
	b, err := json.Marshal(req)
	if err != nil {
		panic(err)
	}
	return b
}

func r302xbDecodeGemini(t *testing.T, body []byte) *ir.Request {
	t.Helper()
	ic, ok := codec.Inbound("gemini")
	if !ok {
		t.Fatal("gemini inbound missing")
	}
	req, err := ic.DecodeRequest(body)
	if err != nil {
		t.Fatalf("gemini DecodeRequest: %v", err)
	}
	return req
}

// r302xbSystemImage 在 IR.System 里找带载荷的图片块，返回其媒体名。
func r302xbSystemImage(req *ir.Request) (string, bool) {
	for _, b := range req.System {
		if b.Type == ir.BlockImage && b.Media != nil && b.Media.HasPayload() {
			return b.Media.Name, true
		}
	}
	return "", false
}

// TestR302XBGeminiSystemInstructionImageCarried 是核心失败断言：Gemini 官方
// 允许 systemInstruction 带 inlineData 图片（langchain-google-genai 即按
// text+inline_data 组装系统指令）。修复前入站只读 p.Text，图片整段静默蒸发
// （FAIL）；修复后 IR.System 带上图片块（PASS）。
func TestR302XBGeminiSystemInstructionImageCarried(t *testing.T) {
	req := r302xbDecodeGemini(t, r302xbGeminiReq(true))
	name, ok := r302xbSystemImage(req)
	if !ok {
		t.Fatalf("systemInstruction image silently dropped: System=%#v", req.System)
	}
	if name != "ref.png" {
		t.Errorf("system image displayName = %q, want ref.png", name)
	}
	// 文本 part 仍在，且排在图片之前（顺序保真）。
	if len(req.System) == 0 || req.System[0].Type != ir.BlockText || req.System[0].Text != "be terse" {
		t.Errorf("system text part lost or reordered: %#v", req.System)
	}
}

// TestR302XBGeminiSystemImageReachesAnthropic 验证跨族转发：Gemini 入站系统
// 图片经整形后由 Anthropic 出站原生携带（Anthropic 的 system 原生收图）。
// 修复前系统图片在入站即丢，Anthropic 请求体里没有任何 image（FAIL）。
func TestR302XBGeminiSystemImageReachesAnthropic(t *testing.T) {
	req := r302xbDecodeGemini(t, r302xbGeminiReq(true))
	oc, ok := codec.Outbound("anthropic")
	if !ok {
		t.Fatal("anthropic outbound missing")
	}
	le := oc.(codec.LossyEncoder)
	body, _, err := le.EncodeRequestLossy(req.Clone())
	if err != nil {
		t.Fatalf("anthropic EncodeRequestLossy: %v", err)
	}
	var obj struct {
		System []struct {
			Type string `json:"type"`
		} `json:"system"`
	}
	if err := json.Unmarshal(body, &obj); err != nil {
		t.Fatalf("anthropic body not JSON: %v\n%s", err, body)
	}
	found := false
	for _, b := range obj.System {
		if b.Type == "image" {
			found = true
		}
	}
	if !found {
		t.Errorf("anthropic system carries no image block (Gemini system image lost): %s", body)
	}
}

// TestR302XBGeminiSystemInstructionTextOnly 是对照：纯文本系统指令原样解码，
// 不引入媒体块（修复前后均 PASS）。
func TestR302XBGeminiSystemInstructionTextOnly(t *testing.T) {
	req := r302xbDecodeGemini(t, r302xbGeminiReq(false))
	if _, ok := r302xbSystemImage(req); ok {
		t.Errorf("text-only systemInstruction must not yield an image block: %#v", req.System)
	}
	if len(req.System) != 1 || req.System[0].Type != ir.BlockText || req.System[0].Text != "be terse" {
		t.Errorf("text-only system decoded wrong: %#v", req.System)
	}
}

// TestR302XBGeminiNoSystemInstruction 是对照：没有 systemInstruction 时
// IR.System 为空（修复前后均 PASS）。
func TestR302XBGeminiNoSystemInstruction(t *testing.T) {
	body := []byte(`{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
	req := r302xbDecodeGemini(t, body)
	if len(req.System) != 0 {
		t.Errorf("absent systemInstruction must yield empty System: %#v", req.System)
	}
	if strings.Contains(string(body), "systemInstruction") {
		t.Fatal("fixture unexpectedly contains systemInstruction")
	}
}
