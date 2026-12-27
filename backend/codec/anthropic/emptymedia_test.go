package anthropic

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// 只带 file_id 的文档（无 base64/URL）：官方 anthropic 0.105.2 的 document source union
// 实测只有 base64/url/plain_text/content，不含 {type:"file",file_id}。出站必须整块跳过
// （不伪造 file 源也不写缺 data 的 base64 源），保留同消息文本并报「未作为媒体投递」注记。
func TestEncodeSkipsFileIDOnlyDocumentWithoutFabricatingFileSource(t *testing.T) {
	req := &ir.Request{
		Model: "m",
		Messages: []ir.Message{{
			Role: ir.RoleUser,
			Content: []ir.Block{
				{Type: ir.BlockText, Text: "read this"},
				{Type: ir.BlockDocument, Media: &ir.Media{Name: "x.pdf", FileID: "file-abc"}},
			},
		}},
	}
	body, notes, err := outboundCodec{}.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	s := string(body)
	if strings.Contains(s, `"type":"file"`) || strings.Contains(s, "file-abc") || strings.Contains(s, `"type":"base64"`) {
		t.Fatalf("file_id-only 文档编出了非法源: %s", s)
	}
	if !strings.Contains(s, "read this") {
		t.Fatalf("同消息的文本部件被误伤: %s", s)
	}
	found := false
	for _, n := range notes {
		if strings.Contains(n, "document blocks") && strings.Contains(n, "it is not sent as media") {
			found = true
		}
	}
	if !found {
		t.Fatalf("缺文档 file_id 未投递的有损注记: %v", notes)
	}
}

// 空壳音频同样跳过（此前守卫只覆盖图片）。
func TestEncodeSkipsEmptyShellAudio(t *testing.T) {
	req := &ir.Request{
		Model: "m",
		Messages: []ir.Message{{
			Role:    ir.RoleUser,
			Content: []ir.Block{{Type: ir.BlockAudio, Media: &ir.Media{FileID: "audio-1"}}},
		}},
	}
	body, err := outboundCodec{}.EncodeRequest(req)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if strings.Contains(string(body), `"type":"image"`) || strings.Contains(string(body), "audio-1") {
		t.Fatalf("空壳音频编出了非法形状或泄了 file_id: %s", body)
	}
}
