package anthropic

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// 官方 CitationsWebSearchResultLocation 必填 url / cited_text / encrypted_index。
// 跨协议投影来的引用（没有 Raw、没有 EncryptedIndex）此前因 omitempty 漏掉
// encrypted_index（无 URL 时还漏 url），官方 SDK Message.model_validate 直接报
// Field required。
func TestSynthesizedCitationAlwaysWritesRequiredKeys(t *testing.T) {
	resp := &ir.Response{
		ID: "msg_r96", Model: "claude", StopReason: ir.StopEndTurn,
		Content: []ir.Block{{Type: ir.BlockText, Text: "北京今天晴",
			Citations: []ir.Citation{
				{URL: "https://w.test", Title: "T", CitedText: "晴"},
				{CitedText: "北京", Start: 0, End: 2},
			}}},
	}
	body, err := EncodeResponse(resp)
	if err != nil {
		t.Fatalf("EncodeResponse: %v", err)
	}
	var parsed struct {
		Content []struct {
			Citations []map[string]json.RawMessage `json:"citations"`
		} `json:"content"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	cs := parsed.Content[0].Citations
	if len(cs) != 2 {
		t.Fatalf("want 2 citations, got %s", body)
	}
	for i, c := range cs {
		if _, ok := c["encrypted_index"]; !ok {
			t.Fatalf("[%d] encrypted_index missing: %s", i, body)
		}
		if _, ok := c["url"]; !ok {
			t.Fatalf("[%d] url missing: %s", i, body)
		}
	}
	var ei0 string
	if err := json.Unmarshal(cs[0]["encrypted_index"], &ei0); err != nil || ei0 != "" {
		t.Fatalf("cross-protocol citation should carry empty encrypted_index, got %s", cs[0]["encrypted_index"])
	}
}

// 流式 citations_delta 与非流式共用 encodeCitations，同样必须带 encrypted_index 键。
func TestStreamSynthesizedCitationWritesEncryptedIndex(t *testing.T) {
	enc := newStreamEncoder()
	var sb strings.Builder
	for _, ev := range []ir.Event{
		{Type: ir.EvMessageStart, MessageID: "msg_s1"},
		{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockText}},
		{Type: ir.EvTextDelta, Index: 0, Text: "北京今天晴"},
		{Type: ir.EvCitation, Index: 0, Citations: []ir.Citation{{URL: "https://w.test", CitedText: "晴"}}},
	} {
		frames, err := enc.Encode(ev)
		if err != nil {
			t.Fatalf("Encode: %v", err)
		}
		for _, f := range frames {
			sb.Write(f)
			sb.WriteByte('\n')
		}
	}
	s := sb.String()
	if !strings.Contains(s, `"encrypted_index":""`) {
		t.Fatalf("stream citations_delta missing encrypted_index key: %s", s)
	}
}
