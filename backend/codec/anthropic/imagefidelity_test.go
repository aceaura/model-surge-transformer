package anthropic

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// 空壳图片不得编出缺 media_type 与 data 的 base64 source（上游 400 拒整轮）：
// 部件跳过；若它是消息里唯一的部件，整条落约定占位而不是空 content 数组。
func TestEncodeSkipsEmptyShellImage(t *testing.T) {
	req := &ir.Request{
		Model: "m",
		Messages: []ir.Message{{
			Role: ir.RoleUser,
			Content: []ir.Block{
				{Type: ir.BlockImage, Media: &ir.Media{}},
			},
		}},
	}
	body, err := outboundCodec{}.EncodeRequest(req)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	s := string(body)
	if strings.Contains(s, `"type":"image"`) {
		t.Fatalf("空壳图片编出了非法形状: %s", s)
	}
	if !strings.Contains(s, codec.ConversationPlaceholder) {
		t.Fatalf("消息被部件拖空后没落占位: %s", s)
	}
}

// 只带 file_id 的 Responses 图片投到 anthropic：官方 anthropic image.source union 不含
// {type:"file",file_id}（ImageFileRef 假），图片整块未投递——报「image file reference」
// 整块丢弃，且不再叠报「上游会按默认档切图」的 detail 注记（图都没送到，叠报是假话）。
func TestForeignImageFileRefDroppedOnAnthropicAndNoted(t *testing.T) {
	req := &ir.Request{
		Model: "m",
		Messages: []ir.Message{{
			Role: ir.RoleUser,
			Content: []ir.Block{
				{Type: ir.BlockText, Text: "what is this"},
				{Type: ir.BlockImage, Media: &ir.Media{FileID: "file-abc", Detail: "high"}},
			},
		}},
	}
	body, notes, err := outboundCodec{}.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	s := string(body)
	if strings.Contains(s, "file-abc") || strings.Contains(s, `"type":"file"`) {
		t.Fatalf("图片 file_id 被伪造成 file 源发出: %s", s)
	}
	var refNote, detailNote bool
	for _, n := range notes {
		if strings.Contains(n, "image file reference") {
			refNote = true
		}
		if strings.Contains(n, "image detail") {
			detailNote = true
		}
	}
	if !refNote {
		t.Fatalf("缺图片 file reference 丢弃注记: %v", notes)
	}
	if detailNote {
		t.Fatalf("图片未投递却叠报了 image detail 注记: %v", notes)
	}
}
