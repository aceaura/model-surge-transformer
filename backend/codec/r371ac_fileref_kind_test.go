// Placement: backend/codec/r371ac_fileref_kind_test.go
// Package: codec_test (external test package; blank-imports the four families
// for registry, named-imports chatcompletions/responses for DecodeRequest).
//
// W39 Lane C：通用文件槽位（chat 的 file part / responses 的 input_file）里
// 纯 file_id 引用（无 base64、无 URL）被按 filename 后缀嗅成 image/audio 块，
// 误投进图片/音频专用编码路径：chat 出站对 file_id-only 图片整块跳过（本可经
// file part 原样投递的引用凭空消失）、responses 同族往返把 input_file 改写成
// input_image / input_audio（wire 形状损坏），诊断还谎称「图片槽位不认 file_id」
// （客户端用的根本不是图片槽位）。修复后纯引用一律落 BlockFile，有载荷时仍按
// 嗅探分流。以下钉住同族逐形往返、跨族正确投影与块类型，对照组钉住 PDF 引用、
// 有载荷嗅探、input_image 载体与 anthropic 不伪造不受影响。
package codec_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	"github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

const r371acFileID = "file-Wx9kLm2pQ7"
const r371acPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

func r371acChatBody(filename string) string {
	return `{"model":"m","messages":[{"role":"user","content":[{"type":"file","file":{"filename":"` + filename + `","file_id":"` + r371acFileID + `"}}]}]}`
}

func r371acRespBody(filename string) string {
	return `{"model":"m","input":[{"role":"user","content":[{"type":"input_file","filename":"` + filename + `","file_id":"` + r371acFileID + `"}]}]}`
}

func r371acEncode(t *testing.T, name string, req *ir.Request) string {
	t.Helper()
	oc, ok := codec.Outbound(name)
	if !ok {
		t.Fatalf("outbound %q 未注册", name)
	}
	body, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("%s EncodeRequest: %v", name, err)
	}
	return string(body)
}

// 核心 1：chat file part（图片名 + file_id）同族往返必须原样带回 file part，不得整块跳过。
func TestR371ACChatFileImageNameRefRoundTrip(t *testing.T) {
	req, err := chatcompletions.DecodeRequest([]byte(r371acChatBody("photo.png")))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	s := r371acEncode(t, codec.ProtocolChatCompletions, req)
	if !strings.Contains(s, `"file_id":"`+r371acFileID+`"`) || !strings.Contains(s, `"type":"file"`) {
		t.Fatalf("chat 同族往返丢失了可投递的 file 引用: %s", s)
	}
}

// 核心 2：responses input_file（图片名 + file_id）同族往返必须仍是 input_file，不得改写成 input_image。
func TestR371ACResponsesInputFileImageNameRefRoundTrip(t *testing.T) {
	req, err := responses.DecodeRequest([]byte(r371acRespBody("photo.png")))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	s := r371acEncode(t, codec.ProtocolResponses, req)
	if !strings.Contains(s, `"type":"input_file"`) || !strings.Contains(s, `"file_id":"`+r371acFileID+`"`) {
		t.Fatalf("responses 同族往返未保住 input_file: %s", s)
	}
	if strings.Contains(s, `"type":"input_image"`) {
		t.Fatalf("input_file 被改写成 input_image（wire 形状损坏）: %s", s)
	}
}

// 核心 3：responses input_file（音频名 + file_id）同族往返必须仍是 input_file，不得改写成 input_audio。
func TestR371ACResponsesInputFileAudioNameRefRoundTrip(t *testing.T) {
	req, err := responses.DecodeRequest([]byte(r371acRespBody("voice.mp3")))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	s := r371acEncode(t, codec.ProtocolResponses, req)
	if !strings.Contains(s, `"type":"input_file"`) {
		t.Fatalf("responses 同族往返未保住 input_file: %s", s)
	}
	if strings.Contains(s, `"type":"input_audio"`) {
		t.Fatalf("input_file 被改写成 input_audio（wire 形状损坏）: %s", s)
	}
}

// 核心 4：chat file part（图片名 + file_id）跨族投 responses 必须落 input_file，不得落 input_image。
func TestR371ACChatFileImageNameRefToResponses(t *testing.T) {
	req, err := chatcompletions.DecodeRequest([]byte(r371acChatBody("photo.png")))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	s := r371acEncode(t, codec.ProtocolResponses, req)
	if !strings.Contains(s, `"type":"input_file"`) || strings.Contains(s, `"type":"input_image"`) {
		t.Fatalf("跨族投影未落 input_file: %s", s)
	}
}

// 核心 5：纯 file_id 引用（图片名）解码块类型必须是 BlockFile，不得嗅成 BlockImage。
func TestR371ACFileRefBlockKindIsFile(t *testing.T) {
	req, err := chatcompletions.DecodeRequest([]byte(r371acChatBody("photo.png")))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	b := req.Messages[0].Content[0]
	if b.Type != ir.BlockFile {
		t.Fatalf("纯 file_id 引用块类型 = %q, want file（被嗅成 %q）", b.Type, b.Type)
	}
	if b.Media == nil || b.Media.FileID != r371acFileID {
		t.Fatalf("file_id 未进 FileID 槽位: %+v", b.Media)
	}
}

// 对照 1：PDF 名 + file_id 同族往返既有行为不受影响（仍原样带回）。
func TestR371ACChatFilePdfRefRoundTrip(t *testing.T) {
	req, err := chatcompletions.DecodeRequest([]byte(r371acChatBody("spec.pdf")))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	s := r371acEncode(t, codec.ProtocolChatCompletions, req)
	if !strings.Contains(s, `"file_id":"`+r371acFileID+`"`) {
		t.Fatalf("PDF 引用同族往返被破坏: %s", s)
	}
}

// 对照 2：有载荷（file_data data URI）仍按嗅探分流为图片块，修复不影响载荷嗅探。
func TestR371ACFileDataPayloadStillSniffed(t *testing.T) {
	body := `{"model":"m","messages":[{"role":"user","content":[{"type":"file","file":{"filename":"photo.png","file_data":"data:image/png;base64,` + r371acPNG + `"}}]}]}`
	req, err := chatcompletions.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if b := req.Messages[0].Content[0]; b.Type != ir.BlockImage {
		t.Fatalf("有载荷图片应嗅成 image 块, got %q", b.Type)
	}
}

// 对照 3：responses input_image 的 file_id 载体仍解成 BlockImage（不受 input_file 修复影响）。
func TestR371ACInputImageFileIDStillImage(t *testing.T) {
	body := `{"model":"m","input":[{"role":"user","content":[{"type":"input_image","file_id":"` + r371acFileID + `"}]}]}`
	req, err := responses.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if b := req.Messages[0].Content[0]; b.Type != ir.BlockImage {
		t.Fatalf("input_image file_id 应解成 image 块, got %q", b.Type)
	}
}

// 对照 4：纯 file_id 引用投 anthropic 不得伪造 file 源（无原生引用槽位，整块跳过）。
func TestR371ACFileRefToAnthropicNotForged(t *testing.T) {
	req, err := chatcompletions.DecodeRequest([]byte(r371acChatBody("photo.png")))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	s := r371acEncode(t, codec.ProtocolAnthropic, req)
	if strings.Contains(s, r371acFileID) {
		t.Fatalf("file_id 被伪造进 anthropic body: %s", s)
	}
}
