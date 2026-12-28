// Placement: backend/codec/gemini/r374nc_candidate_select_test.go
// Package: gemini (internal test package; exercises DecodeResponseLossy and the
// stream decoder's candidate selection / dropped-candidate counting directly).
package gemini

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// 轮次 W40 车道 C：Gemini 响应解码的承载候选选定与丢弃路数计数。
// chat 一族已由 r287tc 钉住两条不变量——(1) 优先 index 0，上游没回 0（如只回
// index 2/5）时退到最小 index 承载，而不是把整份回答塌成空白；(2) 丢弃路数按
// 「不同索引」计，不按最大 index 虚报（稀疏 0 与 3 只丢 1 路，不是 3 路）。
// Gemini 解码器（非流式 DecodeResponseLossy 与流式 streamDecoder）此前独缺这两条：
// 只认 index 0，缺 0 时整份正文蒸发却仍报「dropped N extra」（N 还是最大 index），
// 客户端拿到空回答且注记谎称保留了主候选。本测试把 chat 的同一判据镜像到 gemini。

func r374ncText(resp *ir.Response) string {
	var b strings.Builder
	for _, blk := range resp.Content {
		if blk.Type == ir.BlockText {
			b.WriteString(blk.Text)
		}
	}
	return b.String()
}

func r374ncCountCandNotes(notes []string) int {
	n := 0
	for _, s := range notes {
		if strings.Contains(s, "extra response candidate") {
			n++
		}
	}
	return n
}

func r374ncHasExactNote(notes []string, want string) bool {
	for _, s := range notes {
		if s == want {
			return true
		}
	}
	return false
}

func r374ncStreamNotes(t *testing.T, frames ...string) []string {
	t.Helper()
	dec := newStreamDecoder()
	for _, f := range frames {
		if _, err := dec.Feed("", f); err != nil {
			t.Fatalf("Feed: %v", err)
		}
	}
	dec.Finish()
	return dec.Notes()
}

// 缺 index 0：只回 index 2 一路，必须退到它承载正文与停因，而不是塌成空白；
// 唯一候选被保留，没有任何「额外候选」被丢，不该报多候选注记。
func TestR374NCWholeMissingZeroKeepsLowestCandidate(t *testing.T) {
	body := `{"responseId":"gWx9kLm2pQ7","modelVersion":"m","candidates":[` +
		`{"index":2,"content":{"role":"model","parts":[{"text":"ONLY"}]},"finishReason":"STOP"}]}`
	resp, notes, err := DecodeResponseLossy([]byte(body))
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	if txt := r374ncText(resp); txt != "ONLY" {
		t.Errorf("缺 index 0 应退到最小 index 承载正文，实得 %q（want ONLY）", txt)
	}
	if resp.StopReason != ir.StopEndTurn {
		t.Errorf("停因应取自被保留候选，实得 %q（want end_turn）", resp.StopReason)
	}
	if r374ncCountCandNotes(notes) != 0 {
		t.Errorf("唯一候选被保留，不该报多候选丢弃：%v", notes)
	}
}

// 稀疏 index（0 与 3）：留 0 丢 3，按不同索引计只丢 1 路，不是按最大 index 报 3。
func TestR374NCWholeSparseDroppedCount(t *testing.T) {
	body := `{"responseId":"gWx9kLm2pQ7","modelVersion":"m","candidates":[` +
		`{"index":0,"content":{"role":"model","parts":[{"text":"zero"}]},"finishReason":"STOP"},` +
		`{"index":3,"content":{"role":"model","parts":[{"text":"three"}]},"finishReason":"STOP"}]}`
	resp, notes, err := DecodeResponseLossy([]byte(body))
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	if txt := r374ncText(resp); txt != "zero" {
		t.Errorf("text = %q, want zero", txt)
	}
	if !r374ncHasExactNote(notes, codec.DroppedCandidatesNote(1)) || r374ncCountCandNotes(notes) != 1 {
		t.Errorf("稀疏 0 与 3 只丢 1 路：notes = %v, want %q", notes, codec.DroppedCandidatesNote(1))
	}
}

// 流式稀疏 index（0 与 2）：同样按不同索引计只丢 1 路，恒一条说明。
func TestR374NCStreamSparseCandidateNote(t *testing.T) {
	notes := r374ncStreamNotes(t,
		`{"responseId":"gWx9kLm2pQ7","modelVersion":"m","candidates":[`+
			`{"index":0,"content":{"parts":[{"text":"A"}]}},{"index":2,"content":{"parts":[{"text":"X"}]}}]}`,
		`{"responseId":"gWx9kLm2pQ7","candidates":[`+
			`{"index":2,"content":{"parts":[{"text":"Y"}]}},{"index":0,"content":{"parts":[{"text":"B"}]}}]}`,
		`{"responseId":"gWx9kLm2pQ7","candidates":[{"index":0,"finishReason":"STOP"}],"usageMetadata":{"candidatesTokenCount":2}}`,
	)
	if !r374ncHasExactNote(notes, codec.DroppedCandidatesNote(1)) || r374ncCountCandNotes(notes) != 1 {
		t.Errorf("流式稀疏 0 与 2 只丢 1 路：notes = %v, want %q", notes, codec.DroppedCandidatesNote(1))
	}
}

// 正控：连续 0/1/2 留 0 丢 2 路、正文取第一路；单路 0 不报。与既有
// responsefidelity 矩阵同判据，确保镜像修复不改动正常多候选/单候选行为。
func TestR374NCPositiveContiguousAndSingle(t *testing.T) {
	triBody := `{"responseId":"gWx9kLm2pQ7","modelVersion":"m","candidates":[` +
		`{"index":0,"content":{"role":"model","parts":[{"text":"one"}]},"finishReason":"STOP"},` +
		`{"index":1,"content":{"role":"model","parts":[{"text":"two"}]},"finishReason":"STOP"},` +
		`{"index":2,"content":{"role":"model","parts":[{"text":"three"}]},"finishReason":"STOP"}]}`
	resp, notes, err := DecodeResponseLossy([]byte(triBody))
	if err != nil {
		t.Fatalf("tri DecodeResponseLossy: %v", err)
	}
	if r374ncText(resp) != "one" || !r374ncHasExactNote(notes, codec.DroppedCandidatesNote(2)) || r374ncCountCandNotes(notes) != 1 {
		t.Errorf("连续 0,1,2：text=%q notes=%v, want text=one 且 dropped 2 一次", r374ncText(resp), notes)
	}

	singleBody := `{"responseId":"gWx9kLm2pQ7","modelVersion":"m","candidates":[` +
		`{"index":0,"content":{"role":"model","parts":[{"text":"only"}]},"finishReason":"STOP"}]}`
	sResp, sNotes, err := DecodeResponseLossy([]byte(singleBody))
	if err != nil {
		t.Fatalf("single DecodeResponseLossy: %v", err)
	}
	if r374ncText(sResp) != "only" || r374ncCountCandNotes(sNotes) != 0 {
		t.Errorf("单候选：text=%q notes=%v, want text=only 且无多候选注记", r374ncText(sResp), sNotes)
	}

	sn := r374ncStreamNotes(t,
		`{"responseId":"gWx9kLm2pQ7","modelVersion":"m","candidates":[`+
			`{"index":0,"content":{"parts":[{"text":"one"}]}},{"index":1,"content":{"parts":[{"text":"two"}]}},{"index":2,"content":{"parts":[{"text":"three"}]}}]}`,
		`{"responseId":"gWx9kLm2pQ7","candidates":[{"index":0,"finishReason":"STOP"}],"usageMetadata":{"candidatesTokenCount":3}}`,
	)
	if !r374ncHasExactNote(sn, codec.DroppedCandidatesNote(2)) || r374ncCountCandNotes(sn) != 1 {
		t.Errorf("连续流式 0,1,2：notes=%v, want dropped 2 一次", sn)
	}
}
