// Placement: backend/codec/r392tb_function_response_thoughtsig_test.go
// Package: codec_test (external test package; blank-imports the four families
// for registry).
//
// gemini 请求入站对 functionResponse part 上的 thoughtSignature 整段静默丢弃——
// 既不采集也不报注记。text / inlineData / fileData / functionCall part 的同款签名
// 早已采集（r371aa / textsig / toolsignature 锁定），functionResponse part 是残余面：
// 客户端回放历史时续话凭据蒸发，多轮工具推理链断裂且无说明。修复后：functionResponse
// part 的签名用紧随的仅签名思考块承载（与媒体/text part 同口径），同族往返并回
// functionResponse part 自身逐形还原（mergeSigIntoPrevPart 扩展承接 functionResponse，
// 既有 text/媒体并接与 functionCall 拒绝守卫不变），跨族由统一签名门控剥离并报诊断。
// 对照组钉住无签名 functionResponse 不误增块、functionCall 既有采集不受影响。

package codec_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// r392tbFRBody 构造 model functionCall + user functionResponse（带签名）两轮历史。
func r392tbFRBody(sig string) string {
	fr := `{"functionResponse":{"name":"get_weather","response":{"temp":72}}`
	if sig != "" {
		fr += `,"thoughtSignature":"` + sig + `"`
	}
	fr += `}`
	return `{"model":"gemini-2.5-flash","contents":[` +
		`{"role":"model","parts":[{"functionCall":{"name":"get_weather","args":{"city":"SF"}}}]},` +
		`{"role":"user","parts":[` + fr + `]}]}`
}

// r392tbDecode 解码 gemini 请求体。
func r392tbDecode(t *testing.T, body string) *ir.Request {
	t.Helper()
	ic, ok := codec.Inbound("gemini")
	if !ok {
		t.Fatal("gemini inbound not registered")
	}
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("gemini decode: %v", err)
	}
	return req
}

// r392tbFindSig 返回首个携带给定签名的思考块（找不到返回 nil）。
func r392tbFindSig(req *ir.Request, sig string) *ir.Thinking {
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.Type == ir.BlockThinking && b.Thinking != nil && b.Thinking.Signature == sig {
				return b.Thinking
			}
		}
	}
	return nil
}

// 核心 1：functionResponse part 的签名被采集为仅签名思考块（来源标记 gemini）。
func TestR392TBFunctionResponseSignatureCollected(t *testing.T) {
	req := r392tbDecode(t, r392tbFRBody("sig-fr-Wx9kLm2p"))
	th := r392tbFindSig(req, "sig-fr-Wx9kLm2p")
	if th == nil {
		t.Fatalf("functionResponse thoughtSignature not collected: %+v", req.Messages)
	}
	if th.SignatureFrom != "gemini" {
		t.Errorf("SignatureFrom = %q, want gemini", th.SignatureFrom)
	}
	if th.Text != "" {
		t.Errorf("carrier thinking block should be signature-only, got text %q", th.Text)
	}
}

// 核心 2：同族往返签名并回 functionResponse part 自身，不挪成独立 thought:true part。
func TestR392TBFunctionResponseSignatureRoundTrip(t *testing.T) {
	req := r392tbDecode(t, r392tbFRBody("sig-fr-Wx9kLm2p"))
	oc, ok := codec.Outbound("gemini")
	if !ok {
		t.Fatal("gemini outbound not registered")
	}
	out, _, err := oc.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("gemini encode: %v", err)
	}
	s := string(out)
	if !strings.Contains(s, `"thoughtSignature":"sig-fr-Wx9kLm2p"`) {
		t.Fatalf("roundtrip lost functionResponse signature: %s", s)
	}
	if !strings.Contains(s, `"functionResponse"`) || strings.Contains(s, `"thought":true`) {
		t.Fatalf("signature not re-attached to functionResponse part (moved to standalone thought part): %s", s)
	}
}

// 核心 3：跨族（responses）签名被剥离且报诊断，绝不伪造进外族 body。
func TestR392TBFunctionResponseSignatureCrossFamilyStrippedNoted(t *testing.T) {
	req := r392tbDecode(t, r392tbFRBody("sig-fr-Wx9kLm2p"))
	oc, ok := codec.Outbound("responses")
	if !ok {
		t.Fatal("responses outbound not registered")
	}
	body, notes, err := oc.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("responses encode: %v", err)
	}
	if strings.Contains(string(body), "sig-fr-Wx9kLm2p") {
		t.Fatalf("gemini signature forged into responses body: %s", body)
	}
	found := false
	for _, n := range notes {
		if strings.Contains(n, "thinking signature") {
			found = true
		}
	}
	if !found {
		t.Fatalf("cross-family functionResponse signature drop not noted: %v", notes)
	}
}

// 对照 1：无签名 functionResponse 不误增思考块，往返也不合成 thoughtSignature。
func TestR392TBFunctionResponseWithoutSignatureNoExtraBlock(t *testing.T) {
	req := r392tbDecode(t, r392tbFRBody(""))
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.Type == ir.BlockThinking {
				t.Fatalf("plain functionResponse synthesized thinking block: %+v", b)
			}
		}
	}
	oc, _ := codec.Outbound("gemini")
	out, _, err := oc.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("gemini encode: %v", err)
	}
	if strings.Contains(string(out), "thoughtSignature") {
		t.Fatalf("plain functionResponse synthesized thoughtSignature: %s", out)
	}
}

// 对照 2：functionCall part 的既有签名采集不受影响（toolsignature 同口径）。
func TestR392TBFunctionCallSignatureStillCollected(t *testing.T) {
	req := r392tbDecode(t, `{"model":"m","contents":[{"role":"model","parts":[`+
		`{"functionCall":{"name":"render","args":{}},"thoughtSignature":"sig-fc-Q7rTn4vB"}]}]}`)
	var use *ir.ToolUse
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.ToolUse != nil {
				use = b.ToolUse
			}
		}
	}
	if use == nil || use.Signature != "sig-fc-Q7rTn4vB" || use.SignatureFrom != "gemini" {
		t.Fatalf("functionCall signature collection regressed: %+v", use)
	}
}
