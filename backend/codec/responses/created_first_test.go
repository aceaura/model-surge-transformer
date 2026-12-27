package responses

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// 官方 ResponseStreamManager 的 _create_initial_response 拒绝任何非
// response.created 的首帧，否则抛 RuntimeError（Expected to have received
// `response.created` before `<event>`）。上游在 message_start 之前断流、
// 直接给 EvError 或空流 Finish 时，也必须先发 response.created 再发任何条目帧与终态帧，
// 且所有生命周期帧的 response.id 一致、sequence_number 从 0 连续、created 只发一次。
func TestResponsesCreatedAlwaysPrecedesLifecycleTerminal(t *testing.T) {
	cases := []struct {
		name    string
		events  []ir.Event
		wantEnd string
	}{
		{
			name:    "error without message start",
			events:  []ir.Event{{Type: ir.EvError, Err: ir.NewError(ir.ErrUpstream, 502, "stream_premature_eof", "upstream stream ended prematurely")}},
			wantEnd: evFailed,
		},
		{
			name:    "empty stream finish",
			events:  nil,
			wantEnd: evCompleted,
		},
		{
			name: "block start then error without message start",
			events: []ir.Event{
				{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockText}},
				{Type: ir.EvTextDelta, Index: 0, Text: "hi"},
				{Type: ir.EvError, Err: ir.NewError(ir.ErrUpstream, 502, "stream_premature_eof", "premature")},
			},
			wantEnd: evFailed,
		},
		{
			name: "message stop without message start",
			events: []ir.Event{
				{Type: ir.EvMessageDelta, StopReason: ir.StopEndTurn},
				{Type: ir.EvMessageStop},
			},
			wantEnd: evCompleted,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newStreamEncoder()
			var raw [][]byte
			for _, ev := range tc.events {
				out, err := e.Encode(ev)
				if err != nil {
					t.Fatalf("Encode(%v): %v", ev.Type, err)
				}
				raw = append(raw, out...)
			}
			// 再喂迟到 message_start 与重复 EvMessageStop：不得重复发 created。
			for _, ev := range []ir.Event{
				{Type: ir.EvMessageStart, MessageID: "late_start"},
				{Type: ir.EvMessageStop},
			} {
				out, _ := e.Encode(ev)
				raw = append(raw, out...)
			}
			raw = append(raw, e.Finish()...)

			frames := decodeAllStreamFrames(t, raw)
			if len(frames) == 0 || frames[0].Type != evCreated {
				t.Fatalf("first SSE frame type must be %s, got %+v", evCreated, frames)
			}
			if frames[len(frames)-1].Type != tc.wantEnd {
				t.Fatalf("last frame = %s, want %s", frames[len(frames)-1].Type, tc.wantEnd)
			}

			respID := func(f int) string {
				var r struct {
					ID string `json:"id"`
				}
				if err := json.Unmarshal(frames[f].Raw["response"], &r); err != nil {
					t.Fatalf("response decode frame %d: %v", f, err)
				}
				return r.ID
			}

			firstID := respID(0)
			if firstID == "" {
				t.Fatal("response.created id is empty")
			}
			createdCount := 0
			for i, f := range frames {
				var seq int
				if err := json.Unmarshal(f.Raw["sequence_number"], &seq); err != nil || seq != i {
					t.Fatalf("sequence_number at frame %d = %d (err=%v)", i, seq, err)
				}
				if f.Type == evCreated || f.Type == tc.wantEnd || f.Type == evFailed {
					if id := respID(i); id != firstID {
						t.Fatalf("lifecycle response.id mismatch: %q vs %q", id, firstID)
					}
				}
				if f.Type == evCreated {
					createdCount++
				}
			}
			if createdCount != 1 {
				t.Fatalf("response.created emitted %d times, want 1", createdCount)
			}
		})
	}
}
