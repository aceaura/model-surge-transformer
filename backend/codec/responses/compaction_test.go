package responses

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestCompactionCheckpointRestoresUserSummaryAcrossTargets(t *testing.T) {
	summary := "先前已完成重构并测试通过，剩余任务是补文档。"
	b64 := base64.RawURLEncoding.EncodeToString([]byte(summary))
	in := `{"model":"gpt-5","input":[` +
		`{"type":"message","role":"user","content":[{"type":"input_text","text":"继续"}]},` +
		`{"type":"compaction","id":"cmp_1","encrypted_content":"compact-v1:` + b64 + `"},` +
		`{"type":"compaction","id":"cmp_2","encrypted_content":"{\"type\":\"compaction\",\"content\":\"second handoff\"}"}` +
		`]}`
	req, err := DecodeRequest([]byte(in))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.Type == ir.BlockOpaque {
				t.Fatalf("decodable checkpoint became BlockOpaque: %+v", b.Opaque)
			}
		}
	}
	// 4 个目标（含 anthropic/chat/gemini 外族）都必须编码成功且带上两份摘要文本。
	for _, name := range []string{"anthropic", "chat_completions", "gemini", "responses"} {
		oc, ok := codec.Outbound(name)
		if !ok {
			t.Fatalf("outbound %s not registered", name)
		}
		b, e := oc.EncodeRequest(req.Clone())
		if e != nil {
			t.Fatalf("%s cross-family EncodeRequest failed: %v", name, e)
		}
		s := string(b)
		if !strings.Contains(s, summary) || !strings.Contains(s, "second handoff") {
			t.Fatalf("%s encoded body missing summaries: %s", name, s)
		}
		if strings.Contains(s, `"type":"compaction"`) {
			t.Fatalf("%s body still contains raw compaction item instead of summary text: %s", name, s)
		}
	}

	// 原生密文 compaction 保留 BlockOpaque，同族逐字回吐
	opaqueIn := `{"model":"gpt-5","input":[{"type":"compaction","id":"cmp_native","encrypted_content":"gAAAAopaqueblob"}]}`
	r2, err := DecodeRequest([]byte(opaqueIn))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range r2.Messages {
		for _, b := range m.Content {
			if b.Type == ir.BlockOpaque && b.Opaque != nil && b.Opaque.WireType == "compaction" {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("native encrypted compaction lost BlockOpaque verbatim round-trip")
	}
	back, err := EncodeRequest(r2)
	if err != nil || !strings.Contains(string(back), `"type":"compaction"`) {
		t.Fatalf("same-family compaction round-trip failed: %s %v", back, err)
	}

	if s, ok := compactionCheckpointSummary(wireItem{Type: "compaction", EncryptedContent: "compact-v1:!!!notbase64!!!"}); ok {
		t.Fatalf("invalid base64 accepted: %q", s)
	}
}
