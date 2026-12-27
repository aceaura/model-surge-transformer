package responses

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r209ThinkingBlocks(blocks []ir.Block) []*ir.Thinking {
	var out []*ir.Thinking
	for _, b := range blocks {
		if b.Type == ir.BlockThinking && b.Thinking != nil {
			out = append(out, b.Thinking)
		}
	}
	return out
}

func TestR209ReasoningDualChannelRequestAndResponseDecode(t *testing.T) {
	item := `{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"summary line"}],"content":[{"type":"reasoning_text","text":"raw chain line"}],"encrypted_content":"gAAAA_encrypted_blob"}`

	// 1) 请求解码 + 同族回写：两个通道都保留，且合成单个带 rs_1 id 的 reasoning item。
	req, err := DecodeRequest([]byte(`{"model":"gpt-5","input":[` + item + `]}`))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	var tblocks []*ir.Thinking
	for _, m := range req.Messages {
		tblocks = append(tblocks, r209ThinkingBlocks(m.Content)...)
	}
	if len(tblocks) != 2 {
		t.Fatalf("request reasoning blocks = %d (%+v), want 2 (summary + content)", len(tblocks), tblocks)
	}
	if tblocks[0].Text != "summary line" || tblocks[0].ContentChannel {
		t.Errorf("block 0 should be summary channel text, got %+v", tblocks[0])
	}
	if tblocks[0].ItemID != "rs_1" || tblocks[0].Signature != "gAAAA_encrypted_blob" {
		t.Errorf("block 0 must carry ItemID/Signature identity, got %+v", tblocks[0])
	}
	if tblocks[1].Text != "raw chain line" || !tblocks[1].ContentChannel {
		t.Errorf("block 1 should be content-channel raw text, got %+v", tblocks[1])
	}
	if tblocks[1].ItemID != "" || tblocks[1].Signature != "" {
		t.Errorf("block 1 must not duplicate ItemID/Signature, got %+v", tblocks[1])
	}

	enc, err := EncodeRequest(req)
	if err != nil {
		t.Fatalf("EncodeRequest: %v", err)
	}
	var wireReq struct {
		Input []map[string]any `json:"input"`
	}
	if err := json.Unmarshal(enc, &wireReq); err != nil {
		t.Fatal(err)
	}
	var rItems []map[string]any
	for _, it := range wireReq.Input {
		if it["type"] == itemReasoning {
			rItems = append(rItems, it)
		}
	}
	if len(rItems) != 1 {
		t.Fatalf("round-trip reasoning item count = %d, want 1 merged item: %s", len(rItems), string(enc))
	}
	ri := rItems[0]
	if ri["id"] != "rs_1" || ri["encrypted_content"] != "gAAAA_encrypted_blob" {
		t.Errorf("merged reasoning item lost id/encrypted_content: %v", ri)
	}
	sumRaw, _ := json.Marshal(ri["summary"])
	contRaw, _ := json.Marshal(ri["content"])
	if !strings.Contains(string(sumRaw), "summary line") || !strings.Contains(string(contRaw), "raw chain line") {
		t.Errorf("merged reasoning item must carry both summary and content: %s", enc)
	}

	// 2) 非流式响应解码：两路正文都不丢。
	resp, err := DecodeResponse([]byte(`{"id":"resp_1","object":"response","created_at":1,"model":"gpt-5","status":"completed","output":[` + item + `,{"type":"message","role":"assistant","content":[{"type":"output_text","text":"final answer"}]}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`))
	if err != nil {
		t.Fatalf("DecodeResponse: %v", err)
	}
	rt := r209ThinkingBlocks(resp.Content)
	if len(rt) != 2 || rt[0].Text != "summary line" || rt[1].Text != "raw chain line" || !rt[1].ContentChannel {
		t.Fatalf("response dual-channel thinking lost raw text: %+v", rt)
	}
	if rt[0].Signature != "gAAAA_encrypted_blob" || rt[1].Signature != "" {
		t.Errorf("response signature must be carried once on block 0: %+v", rt)
	}
}

func TestR209ReasoningSingleChannelUnchanged(t *testing.T) {
	// summary-only
	r1, err := DecodeRequest([]byte(`{"model":"gpt-5","input":[{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"SUMM"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	var b1 []*ir.Thinking
	for _, m := range r1.Messages {
		b1 = append(b1, r209ThinkingBlocks(m.Content)...)
	}
	if len(b1) != 1 || b1[0].Text != "SUMM" || b1[0].ContentChannel {
		t.Errorf("summary-only changed: %+v", b1)
	}

	// content-only
	r2, err := DecodeRequest([]byte(`{"model":"gpt-5","input":[{"type":"reasoning","id":"rs_1","summary":[],"content":[{"type":"reasoning_text","text":"INNER"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	var b2 []*ir.Thinking
	for _, m := range r2.Messages {
		b2 = append(b2, r209ThinkingBlocks(m.Content)...)
	}
	if len(b2) != 1 || b2[0].Text != "INNER" || !b2[0].ContentChannel {
		t.Errorf("content-only changed: %+v", b2)
	}
}
