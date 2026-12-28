// Placement: backend/codec/gemini/r377oc_candidate_index_test.go
// Package: gemini (internal test package; exercises DecodeResponseLossy and the
// stream decoder's candidate selection / dropped-candidate counting directly).
package gemini

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// 轮次 W41 车道 C（残余缺陷，基线含 r374nc/496c013）：gemini 非流式缺 index 0
// 时的回退只按「最小 index」选承载候选，不看该候选是否带 content。上游最小
// index 路可能只有 finishReason 没有正文（SAFETY/RECITATION 拦截路），正文在
// 更高 index 的带 content 候选上——此时整份回答仍被塌成空白，且注记谎称只丢
// 了「额外候选」。chat 非流式（r287tc，decode_stream.go:1110-1129）的回退只认
// Message != nil 的路、丢弃计数也只计 Message != nil 的被丢路；r374nc 提交
// 声称与 chat 同口径但只镜像了一半。本测试钉住残余两条：
// (1) 缺 0 回退必须跳过无 content 候选，取最小「带 content」index 承载正文；
//     全部无 content 时才退回最小 index 承载停因。
// (2) 丢弃路数只计带 content 的被丢候选，finish-only 候选不虚报。
// 流式不动：chat 流式本就按全部非零索引计（decode_stream.go:268-271），
// r374nc 流式口径已对齐。

func r377ocText(resp *ir.Response) string {
	var b strings.Builder
	for _, blk := range resp.Content {
		if blk.Type == ir.BlockText {
			b.WriteString(blk.Text)
		}
	}
	return b.String()
}

func r377ocHasExactNote(notes []string, want string) bool {
	for _, s := range notes {
		if s == want {
			return true
		}
	}
	return false
}

func r377ocCountCandNotes(notes []string) int {
	n := 0
	for _, s := range notes {
		if strings.Contains(s, "extra response candidate") {
			n++
		}
	}
	return n
}

func r377ocStreamNotes(t *testing.T, frames ...string) []string {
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

// 核心缺陷：缺 0，最小 index 2 只有 finishReason 无 content，正文在 index 5。
// 必须取 5 承载「five」与停因；finish-only 的 2 无正文可丢，不报多候选注记。
// 基线（r374nc）按最小 index 选 2 → 正文塌空 + 虚报 dropped 1。
func TestR377OCWholeFinishOnlyLowestFallsBackToContent(t *testing.T) {
	body := `{"responseId":"resp_Wx9kLm2pQ7","modelVersion":"m","candidates":[` +
		`{"index":2,"finishReason":"STOP"},` +
		`{"index":5,"content":{"role":"model","parts":[{"text":"five"}]},"finishReason":"STOP"}]}`
	resp, notes, err := DecodeResponseLossy([]byte(body))
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	if txt := r377ocText(resp); txt != "five" {
		t.Errorf("缺 0 且最小 index 无 content 应回退到带 content 的 5，实得 %q（want five）", txt)
	}
	if resp.StopReason != ir.StopEndTurn {
		t.Errorf("停因应取自被保留候选，实得 %q（want end_turn）", resp.StopReason)
	}
	if r377ocCountCandNotes(notes) != 0 {
		t.Errorf("finish-only 候选无正文可丢，不该报多候选丢弃：%v", notes)
	}
}

// 计数口径：index 0 带正文在场，index 3 只有 finishReason。0 承载，3 无正文
// 可丢，不报注记（chat 只计 Message != nil 的被丢路）。基线虚报 dropped 1。
func TestR377OCWholeContentlessDropNotCounted(t *testing.T) {
	body := `{"responseId":"resp_Wx9kLm2pQ7","modelVersion":"m","candidates":[` +
		`{"index":0,"content":{"role":"model","parts":[{"text":"zero"}]},"finishReason":"STOP"},` +
		`{"index":3,"finishReason":"STOP"}]}`
	resp, notes, err := DecodeResponseLossy([]byte(body))
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	if txt := r377ocText(resp); txt != "zero" {
		t.Errorf("text = %q, want zero", txt)
	}
	if r377ocCountCandNotes(notes) != 0 {
		t.Errorf("finish-only 被丢候选不计路数：notes = %v, want 无多候选注记", notes)
	}
}

// 全部候选无 content：退回最小 index 承载停因（SAFETY → content_filter），
// 无正文可丢不报注记。基线选 2 停因正确但虚报 dropped 1。
func TestR377OCWholeNoContentKeepsLowestFinish(t *testing.T) {
	body := `{"responseId":"resp_Wx9kLm2pQ7","modelVersion":"m","candidates":[` +
		`{"index":2,"finishReason":"SAFETY"},` +
		`{"index":5,"finishReason":"STOP"}]}`
	resp, notes, err := DecodeResponseLossy([]byte(body))
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	if txt := r377ocText(resp); txt != "" {
		t.Errorf("无 content 候选不该产出正文，实得 %q", txt)
	}
	if resp.StopReason != ir.StopContentFilter {
		t.Errorf("停因应取自最小 index 的 SAFETY，实得 %q（want content_filter）", resp.StopReason)
	}
	if r377ocCountCandNotes(notes) != 0 {
		t.Errorf("全部 finish-only 无正文可丢：notes = %v, want 无多候选注记", notes)
	}
}

// 混合稀疏：缺 0，index 1 带正文、3 finish-only、4 带正文。取 1；被丢的
// 带正文候选只有 4 一路 → dropped 1（3 不计）。基线报 dropped 2。
func TestR377OCWholeMixedContentlessAndContent(t *testing.T) {
	body := `{"responseId":"resp_Wx9kLm2pQ7","modelVersion":"m","candidates":[` +
		`{"index":3,"finishReason":"STOP"},` +
		`{"index":1,"content":{"role":"model","parts":[{"text":"one"}]},"finishReason":"STOP"},` +
		`{"index":4,"content":{"role":"model","parts":[{"text":"four"}]},"finishReason":"STOP"}]}`
	resp, notes, err := DecodeResponseLossy([]byte(body))
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	if txt := r377ocText(resp); txt != "one" {
		t.Errorf("text = %q, want one", txt)
	}
	if !r377ocHasExactNote(notes, codec.DroppedCandidatesNote(1)) || r377ocCountCandNotes(notes) != 1 {
		t.Errorf("只丢带正文的 4 一路：notes = %v, want %q", notes, codec.DroppedCandidatesNote(1))
	}
}

// 正控（与 r374nc 锁定同判据，修复前后都必须过）：缺 0 单路带 content 保留；
// 稀疏 0/3 均带 content 丢 1；连续 0/1/2 丢 2。
func TestR377OCControlR374NCParity(t *testing.T) {
	single := `{"responseId":"resp_Wx9kLm2pQ7","modelVersion":"m","candidates":[` +
		`{"index":2,"content":{"role":"model","parts":[{"text":"ONLY"}]},"finishReason":"STOP"}]}`
	resp, notes, err := DecodeResponseLossy([]byte(single))
	if err != nil {
		t.Fatalf("single: %v", err)
	}
	if r377ocText(resp) != "ONLY" || resp.StopReason != ir.StopEndTurn || r377ocCountCandNotes(notes) != 0 {
		t.Errorf("缺 0 单路：text=%q stop=%q notes=%v", r377ocText(resp), resp.StopReason, notes)
	}

	sparse := `{"responseId":"resp_Wx9kLm2pQ7","modelVersion":"m","candidates":[` +
		`{"index":0,"content":{"role":"model","parts":[{"text":"zero"}]},"finishReason":"STOP"},` +
		`{"index":3,"content":{"role":"model","parts":[{"text":"three"}]},"finishReason":"STOP"}]}`
	resp, notes, err = DecodeResponseLossy([]byte(sparse))
	if err != nil {
		t.Fatalf("sparse: %v", err)
	}
	if r377ocText(resp) != "zero" || !r377ocHasExactNote(notes, codec.DroppedCandidatesNote(1)) || r377ocCountCandNotes(notes) != 1 {
		t.Errorf("稀疏 0/3：text=%q notes=%v", r377ocText(resp), notes)
	}

	tri := `{"responseId":"resp_Wx9kLm2pQ7","modelVersion":"m","candidates":[` +
		`{"index":0,"content":{"role":"model","parts":[{"text":"one"}]},"finishReason":"STOP"},` +
		`{"index":1,"content":{"role":"model","parts":[{"text":"two"}]},"finishReason":"STOP"},` +
		`{"index":2,"content":{"role":"model","parts":[{"text":"three"}]},"finishReason":"STOP"}]}`
	resp, notes, err = DecodeResponseLossy([]byte(tri))
	if err != nil {
		t.Fatalf("tri: %v", err)
	}
	if r377ocText(resp) != "one" || !r377ocHasExactNote(notes, codec.DroppedCandidatesNote(2)) || r377ocCountCandNotes(notes) != 1 {
		t.Errorf("连续 0/1/2：text=%q notes=%v", r377ocText(resp), notes)
	}
}

// 正控：index 0 SAFETY 无 content 单路——停因 content_filter 保留、无注记。
// 修复不得动摇 index 0 在场时的安全拦截承载（r374nc 注释明示的行为）。
func TestR377OCControlSafetyZeroNoContent(t *testing.T) {
	body := `{"responseId":"resp_Wx9kLm2pQ7","modelVersion":"m","candidates":[` +
		`{"index":0,"finishReason":"SAFETY"}]}`
	resp, notes, err := DecodeResponseLossy([]byte(body))
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	if r377ocText(resp) != "" || resp.StopReason != ir.StopContentFilter || r377ocCountCandNotes(notes) != 0 {
		t.Errorf("index0 SAFETY：text=%q stop=%q notes=%v", r377ocText(resp), resp.StopReason, notes)
	}
}

// 正控：流式稀疏 0/2 按不同索引丢 1（r374nc 已对齐 chat 流式口径，本修复
// 不动流式；修复前后都必须过）。
func TestR377OCControlStreamSparseUnchanged(t *testing.T) {
	notes := r377ocStreamNotes(t,
		`{"responseId":"resp_Wx9kLm2pQ7","modelVersion":"m","candidates":[`+
			`{"index":0,"content":{"parts":[{"text":"A"}]}},{"index":2,"content":{"parts":[{"text":"X"}]}}]}`,
		`{"responseId":"resp_Wx9kLm2pQ7","candidates":[{"index":0,"finishReason":"STOP"}],"usageMetadata":{"candidatesTokenCount":2}}`,
	)
	if !r377ocHasExactNote(notes, codec.DroppedCandidatesNote(1)) || r377ocCountCandNotes(notes) != 1 {
		t.Errorf("流式稀疏 0/2：notes=%v, want dropped 1 一次", notes)
	}
}
