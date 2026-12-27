package anthropic

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// 经官方 anthropic==0.105.2 实测（TypeAdapter(ImageBlockParam/DocumentBlockParam)），
// image/document 的 source union 并不含 {type:"file",file_id}——写 source.type=file
// 必被上游拒 400（Anthropic Files API 走 container_upload 块而非 image/document.source）。
// 这组测试钉住：入站遇到 source.type=file 时 file_id 仍读进 IR.Media（含按 wire 容器
// 还原块型），但出站绝不编出非法 file 源、file_id-only 块跳过并交由有损诊断报损；
// base64 源不受影响、FileID 熬过 Clone。

const imgFileBody = `{"type":"image","source":{"type":"file","file_id":"file_img_1"}}`

const docFileBody = `{"type":"document","source":{"type":"file","file_id":"file_doc_1"},"title":"report.pdf"}`

func TestImageFileSourceDecodedIntoIR(t *testing.T) {
	reqBody := `{"model":"claude-opus-5","messages":[{"role":"user","content":[` + imgFileBody + `]}]}`
	req, err := DecodeRequest([]byte(reqBody))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	blk := req.Messages[0].Content[0]
	if blk.Type != ir.BlockImage {
		t.Fatalf("file 源的图片块型应按 wire 容器还原为 BlockImage，得到 %v", blk.Type)
	}
	if blk.Media == nil || blk.Media.FileID != "file_img_1" {
		t.Fatalf("file_id 没读进 IR.Media：%#v", blk.Media)
	}
}

func TestDocumentFileSourceDecodedIntoIR(t *testing.T) {
	reqBody := `{"model":"claude-opus-5","messages":[{"role":"user","content":[` + docFileBody + `]}]}`
	req, err := DecodeRequest([]byte(reqBody))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	blk := req.Messages[0].Content[0]
	if blk.Type != ir.BlockDocument {
		t.Fatalf("file 源的文档块型应按 wire 容器还原为 BlockDocument，得到 %v", blk.Type)
	}
	if blk.Media == nil || blk.Media.FileID != "file_doc_1" {
		t.Fatalf("file_id 没读进 IR.Media：%#v", blk.Media)
	}
	if blk.Media.Name != "report.pdf" {
		t.Errorf("document.title 应落进 Media.Name，得到 %q", blk.Media.Name)
	}
}

func TestImageFileSourceSkippedOnOutbound(t *testing.T) {
	reqBody := `{"model":"claude-opus-5","messages":[{"role":"user","content":[{"type":"text","text":"hi"},` + imgFileBody + `]}]}`
	req, err := DecodeRequest([]byte(reqBody))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	wire, notes, err := outboundCodec{}.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy: %v", err)
	}
	s := string(wire)
	if strings.Contains(s, `"type":"file"`) || strings.Contains(s, "file_img_1") {
		t.Fatalf("出站伪造了官方不支持的 file 源：%s", s)
	}
	if !strings.Contains(strings.Join(notes, "\n"), "image file reference") {
		t.Fatalf("缺图片 file_id 未投递注记：%v", notes)
	}
}

func TestDocumentFileSourceSkippedOnOutbound(t *testing.T) {
	reqBody := `{"model":"claude-opus-5","messages":[{"role":"user","content":[{"type":"text","text":"hi"},` + docFileBody + `]}]}`
	req, err := DecodeRequest([]byte(reqBody))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	wire, notes, err := outboundCodec{}.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy: %v", err)
	}
	s := string(wire)
	if strings.Contains(s, `"type":"file"`) || strings.Contains(s, "file_doc_1") {
		t.Fatalf("出站伪造了官方不支持的 file 源：%s", s)
	}
	if !strings.Contains(strings.Join(notes, "\n"), "document blocks") {
		t.Fatalf("缺文档未投递有损注记：%v", notes)
	}
}

// IR 直构路径（不经解码器）：图片只带 FileID、无 Data/URL，encodeBlock 应整块跳过
// 而非伪造官方不支持的 source.type=file。
func TestEncodeBlockSkipsImageFileIDOnlyFromIR(t *testing.T) {
	_, ok, err := encodeBlock(ir.Block{Type: ir.BlockImage, Media: &ir.Media{FileID: "file_x"}})
	if err != nil {
		t.Fatalf("encodeBlock: err=%v", err)
	}
	if ok {
		t.Fatal("file_id-only 图片不应编出块")
	}
}

// 音频块只带 FileID：anthropic 没有音频 file 源，encodeBlock 应跳过（ok=false），
// 不凭空造一个非法形状。
func TestEncodeBlockSkipsAudioFileSource(t *testing.T) {
	_, ok, err := encodeBlock(ir.Block{Type: ir.BlockAudio, Media: &ir.Media{FileID: "file_a"}})
	if err != nil {
		t.Fatalf("encodeBlock: %v", err)
	}
	if ok {
		t.Fatalf("anthropic 无音频 file 源，音频 file_id 块应被跳过而非编出")
	}
}

// base64 源不受影响：不带 file_id 时不写 file 源、不写 file_id 键。
func TestBase64SourceUnaffectedByFileID(t *testing.T) {
	body := `{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AAAA"}}`
	reqBody := `{"model":"claude-opus-5","messages":[{"role":"user","content":[` + body + `]}]}`
	req, err := DecodeRequest([]byte(reqBody))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	if req.Messages[0].Content[0].Media.FileID != "" {
		t.Fatalf("base64 源不该有 FileID：%#v", req.Messages[0].Content[0].Media)
	}
	wire, err := EncodeRequest(req)
	if err != nil {
		t.Fatalf("EncodeRequest: %v", err)
	}
	if strings.Contains(string(wire), "file_id") || strings.Contains(string(wire), `"type":"file"`) {
		t.Fatalf("base64 源被误写成 file 源：%s", wire)
	}
}

// FileID 必须熬过 Clone：请求侧编码会 Clone 整份请求，字符串字段随 cloneBlocks 的
// `v := *b.Media` 值拷贝自动带上，此测钉住不漏。
func TestFileIDSurvivesClone(t *testing.T) {
	req := &ir.Request{Model: "m", Messages: []ir.Message{
		{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockImage, Media: &ir.Media{
			FileID: "file_clone",
		}}}},
	}}
	cl := req.Clone()
	m := cl.Messages[0].Content[0].Media
	if m == nil || m.FileID != "file_clone" {
		t.Fatalf("FileID 没熬过 Clone：%#v", m)
	}
}
