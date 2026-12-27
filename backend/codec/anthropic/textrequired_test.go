package anthropic

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestAnthropicEmptyTextBlockKeepsRequiredTextKey(t *testing.T) {
	req := &ir.Request{
		Model: "claude-sonnet-4-5",
		Messages: []ir.Message{{
			Role: ir.RoleUser,
			Content: []ir.Block{
				{Type: ir.BlockText, Text: ""},
				{Type: ir.BlockText, Text: "keep"},
			},
		}},
	}
	reqBody, err := EncodeRequest(req)
	if err != nil {
		t.Fatalf("EncodeRequest: %v", err)
	}
	wb, err := json.Marshal(wireBlock{Type: blockText, Text: ""})
	if err != nil || !bytes.Contains(wb, []byte(`"text":""`)) {
		t.Fatalf("wireBlock empty text lost key: %s %v", wb, err)
	}
	assertBlocksHaveTextKey(t, reqBody, "messages", 1)

	resp := &ir.Response{
		ID: "msg_empty", Model: "claude-sonnet-4-5", StopReason: ir.StopEndTurn,
		Content: []ir.Block{
			{Type: ir.BlockText, Text: ""},
			{Type: ir.BlockRefusal, Text: ""},
			{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "t1", Name: "f", Input: "{}"}},
		},
	}
	for _, enc := range []func(*ir.Response) ([]byte, error){EncodeResponse, (inboundCodec{}).EncodeResponse} {
		body, err := enc(resp)
		if err != nil {
			t.Fatalf("EncodeResponse: %v", err)
		}
		var w map[string]any
		if err := json.Unmarshal(body, &w); err != nil {
			t.Fatal(err)
		}
		blocks := w["content"].([]any)
		if len(blocks) != 3 {
			t.Fatalf("expected 3 blocks, got %s", body)
		}
		for i := 0; i < 2; i++ {
			b := blocks[i].(map[string]any)
			v, ok := b["text"]
			if !ok || v != "" {
				t.Fatalf("block %d missing required text key or wrong value: %s", i, body)
			}
		}
		if _, ok := blocks[2].(map[string]any)["text"]; ok {
			t.Fatalf("tool_use block must not gain text key: %s", body)
		}
	}

	// 非空 text 块字节形状不变（不额外重排或增键）。
	direct, err := json.Marshal(wireBlock{Type: blockText, Text: "abc"})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(direct, []byte(`{"type":"text","text":"abc"}`)) {
		t.Fatalf("non-empty text block bytes changed: %s", direct)
	}
}

func assertBlocksHaveTextKey(t *testing.T, body []byte, rootKey string, want int) {
	t.Helper()
	var w map[string]any
	if err := json.Unmarshal(body, &w); err != nil {
		t.Fatal(err)
	}
	// messages 里取 content 数组块检查所有 type=="text" 的元素。
	found := 0
	for _, mAny := range w[rootKey].([]any) {
		m := mAny.(map[string]any)
		ct, ok := m["content"].([]any)
		if !ok {
			continue
		}
		for _, bAny := range ct {
			b := bAny.(map[string]any)
			if b["type"] != "text" {
				continue
			}
			found++
			if v, ok := b["text"]; !ok || v == nil {
				t.Fatalf("text block missing text key: %s", body)
			}
		}
	}
	if want > 0 && found != want {
		t.Fatalf("found %d text blocks, want %d: %s", found, want, body)
	}
}
