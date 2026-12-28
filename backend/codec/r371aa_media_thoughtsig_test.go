// Placement: backend/codec/r371aa_media_thoughtsig_test.go
// Package: codec_test (external test package; blank-imports the four families
// for registry, named-imports gemini for DecodeRequest/EncodeRequest).
//
// W39 Lane A：gemini 请求入站对媒体 part（inlineData / fileData）上的
// thoughtSignature 整段静默丢弃——既不采集也不报注记。Gemini 3 图像生成会把
// 续话凭据挂在媒体 part 上，客户端回放历史时凭据蒸发，多轮图像推理链断裂。
// 非思考 text part 与 functionCall part 的同款签名早已采集（textsig /
// toolsignature 锁定），媒体两条分支漏了。修复后：媒体 part 的签名用紧随的
// 仅签名思考块承载（与 text part 同口径），同族往返并回媒体 part 自身逐形还原，
// 跨族由统一签名门控剥离并报诊断。以下钉住采集、逐形往返、跨族不伪造，
// 对照组钉住 text/functionCall 既有采集与无签名媒体不误增块。
package codec_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	"github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

const r371aaPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

func r371aaDecode(t *testing.T, body string) *ir.Request {
	t.Helper()
	req, err := gemini.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("gemini.DecodeRequest: %v", err)
	}
	return req
}

// r371aaFindSig 返回首个携带给定签名的思考块（找不到返回 nil）。
func r371aaFindSig(req *ir.Request, sig string) *ir.Thinking {
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.Thinking != nil && b.Thinking.Signature == sig {
				return b.Thinking
			}
		}
	}
	return nil
}

func r371aaInlineBody(sig string) string {
	return `{"contents":[{"role":"model","parts":[{"inlineData":{"mimeType":"image/png","data":"` + r371aaPNG + `"},"thoughtSignature":"` + sig + `"}]}]}`
}

func r371aaFileBody(sig string) string {
	return `{"contents":[{"role":"model","parts":[{"fileData":{"mimeType":"image/png","fileUri":"https://example.com/files/img-1"},"thoughtSignature":"` + sig + `"}]}]}`
}

// 核心 1：inlineData part 的 thoughtSignature 必须被采集为 gemini 族签名思考块。
func TestR371AAInlineDataThoughtSignatureCollected(t *testing.T) {
	req := r371aaDecode(t, r371aaInlineBody("sig-media-BBB"))
	th := r371aaFindSig(req, "sig-media-BBB")
	if th == nil {
		t.Fatalf("inlineData part 的 thoughtSignature 被静默丢弃，未采集为思考块: %+v", req.Messages)
	}
	if th.SignatureFrom != "gemini" {
		t.Errorf("SignatureFrom = %q, want gemini", th.SignatureFrom)
	}
}

// 核心 2：fileData part 的 thoughtSignature 同款采集。
func TestR371AAFileDataThoughtSignatureCollected(t *testing.T) {
	req := r371aaDecode(t, r371aaFileBody("sig-file-CCC"))
	th := r371aaFindSig(req, "sig-file-CCC")
	if th == nil {
		t.Fatalf("fileData part 的 thoughtSignature 被静默丢弃，未采集为思考块: %+v", req.Messages)
	}
	if th.SignatureFrom != "gemini" {
		t.Errorf("SignatureFrom = %q, want gemini", th.SignatureFrom)
	}
}

// 核心 3：inlineData 签名同族往返并回媒体 part 自身（逐形还原，不挪成独立 thought part）。
func TestR371AAInlineDataSignatureRoundTrip(t *testing.T) {
	req := r371aaDecode(t, r371aaInlineBody("sig-media-BBB"))
	out, err := gemini.EncodeRequest(req)
	if err != nil {
		t.Fatalf("gemini.EncodeRequest: %v", err)
	}
	s := string(out)
	if !strings.Contains(s, `"thoughtSignature":"sig-media-BBB"`) {
		t.Fatalf("往返丢失媒体签名: %s", s)
	}
	// 签名必须挂在 inlineData part 上，而不是独立的空 thought part。
	if !strings.Contains(s, `"inlineData"`) || strings.Contains(s, `"thought":true`) {
		t.Fatalf("签名未并回 inlineData part（挪成了独立 thought part）: %s", s)
	}
}

// 核心 4：fileData 签名同族往返并回媒体 part 自身。
func TestR371AAFileDataSignatureRoundTrip(t *testing.T) {
	req := r371aaDecode(t, r371aaFileBody("sig-file-CCC"))
	out, err := gemini.EncodeRequest(req)
	if err != nil {
		t.Fatalf("gemini.EncodeRequest: %v", err)
	}
	s := string(out)
	if !strings.Contains(s, `"thoughtSignature":"sig-file-CCC"`) {
		t.Fatalf("往返丢失媒体签名: %s", s)
	}
	if !strings.Contains(s, `"fileData"`) || strings.Contains(s, `"thought":true`) {
		t.Fatalf("签名未并回 fileData part（挪成了独立 thought part）: %s", s)
	}
}

// 核心 5：跨族（responses）签名被剥离且报诊断，绝不伪造进外族 body。
func TestR371AAMediaSignatureCrossFamilyStrippedNoted(t *testing.T) {
	req := r371aaDecode(t, r371aaInlineBody("sig-media-BBB"))
	oc, ok := codec.Outbound(codec.ProtocolResponses)
	if !ok {
		t.Fatalf("responses outbound 未注册")
	}
	le, ok := oc.(codec.LossyEncoder)
	if !ok {
		t.Fatalf("responses outbound 不实现 LossyEncoder")
	}
	body, notes, err := le.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy: %v", err)
	}
	if strings.Contains(string(body), "sig-media-BBB") {
		t.Fatalf("gemini 签名被伪造进 responses body: %s", body)
	}
	found := false
	for _, n := range notes {
		if strings.Contains(n, "thinking signature") {
			found = true
		}
	}
	if !found {
		t.Fatalf("跨族签名丢弃缺注记: %v", notes)
	}
}

// 对照 1：非思考 text part 的签名既有采集不受影响。
func TestR371AATextPartSignatureStillCollected(t *testing.T) {
	req := r371aaDecode(t, `{"contents":[{"role":"user","parts":[{"text":"hi","thoughtSignature":"sig-text-AAA"}]}]}`)
	if r371aaFindSig(req, "sig-text-AAA") == nil {
		t.Fatalf("text part 签名既有采集被破坏: %+v", req.Messages)
	}
}

// 对照 2：无签名的媒体 part 不凭空多出思考块。
func TestR371AAMediaWithoutSignatureNoExtraBlock(t *testing.T) {
	req := r371aaDecode(t, `{"contents":[{"role":"model","parts":[{"inlineData":{"mimeType":"image/png","data":"`+r371aaPNG+`"}}]}]}`)
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.Type == ir.BlockThinking {
				t.Fatalf("无签名媒体 part 误增思考块: %+v", b)
			}
		}
	}
}

// 对照 3：functionCall part 的签名既有采集不受影响。
func TestR371AAFunctionCallSignatureStillCollected(t *testing.T) {
	req := r371aaDecode(t, `{"contents":[{"role":"model","parts":[{"functionCall":{"name":"render","args":{}},"thoughtSignature":"sig-fc-DDD"}]}]}`)
	found := false
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.ToolUse != nil && b.ToolUse.Signature == "sig-fc-DDD" {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("functionCall part 签名既有采集被破坏: %+v", req.Messages)
	}
}
