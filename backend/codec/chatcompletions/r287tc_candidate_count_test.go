package chatcompletions

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r287tcText(resp *ir.Response) string {
	var b strings.Builder
	for _, blk := range resp.Content {
		if blk.Type == ir.BlockText {
			b.WriteString(blk.Text)
		}
	}
	return b.String()
}

func r287tcCountCandNotes(notes []string) int {
	n := 0
	for _, s := range notes {
		if strings.Contains(s, "extra response candidate") {
			n++
		}
	}
	return n
}

func r287tcHasExactNote(notes []string, want string) bool {
	for _, s := range notes {
		if s == want {
			return true
		}
	}
	return false
}

func r287tcFeedStreamNotes(t *testing.T, sse string) []string {
	t.Helper()
	dec := newStreamDecoder()
	sc := codec.NewFrameScanner(strings.NewReader(sse))
	for sc.Scan() {
		frame := sc.Frame()
		if _, err := dec.Feed(frame.Event, frame.Data); err != nil {
			t.Fatalf("Feed: %v", err)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	dec.Finish()
	return dec.Notes()
}

func TestR287TCWholeSparseDroppedCount(t *testing.T) {
	body := `{"id":"chatcmpl-r287a","model":"m","choices":[` +
		`{"index":0,"message":{"role":"assistant","content":"zero"},"finish_reason":"stop"},` +
		`{"index":3,"message":{"role":"assistant","content":"three"},"finish_reason":"stop"}]}`
	resp, notes, err := DecodeResponseLossy([]byte(body))
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	if txt := r287tcText(resp); txt != "zero" {
		t.Errorf("text = %q, want %q", txt, "zero")
	}
	if !r287tcHasExactNote(notes, codec.DroppedCandidatesNote(1)) || r287tcCountCandNotes(notes) != 1 {
		t.Errorf("indices 0 and 3 drop exactly 1 candidate: notes = %v, want %q", notes, codec.DroppedCandidatesNote(1))
	}
}

func TestR287TCWholeMissingZeroKeepsFirstCandidate(t *testing.T) {
	body := `{"id":"chatcmpl-r287b","model":"m","choices":[` +
		`{"index":5,"message":{"role":"assistant","content":"five"},"finish_reason":"stop"},` +
		`{"index":2,"message":{"role":"assistant","content":"two"},"finish_reason":"stop"}]}`
	resp, notes, err := DecodeResponseLossy([]byte(body))
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	if txt := r287tcText(resp); txt != "two" {
		t.Errorf("without index 0, must keep lowest-indexed candidate: text = %q, want %q", txt, "two")
	}
	if !r287tcHasExactNote(notes, codec.DroppedCandidatesNote(1)) || r287tcCountCandNotes(notes) != 1 {
		t.Errorf("indices 5 and 2 keep one drop one: notes = %v, want %q", notes, codec.DroppedCandidatesNote(1))
	}
}

func TestR287TCStreamSparseCandidateNote(t *testing.T) {
	sse := "data: {\"id\":\"chatcmpl-r287c\",\"model\":\"m\",\"choices\":[" +
		"{\"index\":0,\"delta\":{\"content\":\"A\"}},{\"index\":2,\"delta\":{\"content\":\"X\"}}]}\n\n" +
		"data: {\"id\":\"chatcmpl-r287c\",\"model\":\"m\",\"choices\":[" +
		"{\"index\":2,\"delta\":{\"content\":\"Y\"}},{\"index\":0,\"delta\":{\"content\":\"B\"}}]}\n\n" +
		"data: {\"id\":\"chatcmpl-r287c\",\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
		"data: [DONE]\n\n"
	notes := r287tcFeedStreamNotes(t, sse)
	if !r287tcHasExactNote(notes, codec.DroppedCandidatesNote(1)) || r287tcCountCandNotes(notes) != 1 {
		t.Errorf("stream with repeated index 2 drops exactly 1 candidate: notes = %v, want %q", notes, codec.DroppedCandidatesNote(1))
	}
}

func TestR287TCPositiveControlContiguousAndSingle(t *testing.T) {
	triBody := `{"id":"chatcmpl-r287d","model":"m","choices":[` +
		`{"index":0,"message":{"role":"assistant","content":"one"},"finish_reason":"stop"},` +
		`{"index":1,"message":{"role":"assistant","content":"two"},"finish_reason":"stop"},` +
		`{"index":2,"message":{"role":"assistant","content":"three"},"finish_reason":"stop"}]}`
	resp, notes, err := DecodeResponseLossy([]byte(triBody))
	if err != nil {
		t.Fatalf("tri DecodeResponseLossy: %v", err)
	}
	if r287tcText(resp) != "one" || !r287tcHasExactNote(notes, codec.DroppedCandidatesNote(2)) || r287tcCountCandNotes(notes) != 1 {
		t.Errorf("contiguous 0,1,2: text=%q notes=%v, want text=one and dropped 2 once", r287tcText(resp), notes)
	}

	singleBody := `{"id":"chatcmpl-r287e","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"only"},"finish_reason":"stop"}]}`
	sResp, sNotes, err := DecodeResponseLossy([]byte(singleBody))
	if err != nil {
		t.Fatalf("single DecodeResponseLossy: %v", err)
	}
	if r287tcText(sResp) != "only" || r287tcCountCandNotes(sNotes) != 0 {
		t.Errorf("single candidate: text=%q notes=%v, want text=only and no candidate note", r287tcText(sResp), sNotes)
	}

	sse := "data: {\"id\":\"chatcmpl-r287f\",\"model\":\"m\",\"choices\":[" +
		"{\"index\":0,\"delta\":{\"content\":\"one\"}},{\"index\":1,\"delta\":{\"content\":\"two\"}},{\"index\":2,\"delta\":{\"content\":\"three\"}}]}\n\n" +
		"data: {\"id\":\"chatcmpl-r287f\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
		"data: [DONE]\n\n"
	sn := r287tcFeedStreamNotes(t, sse)
	if !r287tcHasExactNote(sn, codec.DroppedCandidatesNote(2)) || r287tcCountCandNotes(sn) != 1 {
		t.Errorf("contiguous stream 0,1,2: notes=%v, want dropped 2 once", sn)
	}
}
