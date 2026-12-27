package codec_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

const r270waAudioDropNote = "dropped model audio output"
const r270waAudioTranscript = "SPOKEN_TRANSCRIPT_TOKEN"
const r270waAudioID = "audio_01WxYzAbCdEf"
const r270waAudioExpires = int64(1893456000)

var r270waAudioRaw1 = []byte{0x49, 0x44, 0x33, 0x04, 0x00, 0x01, 0xff, 0x00}
var r270waAudioRaw2 = []byte{0xde, 0xad, 0xbe, 0xef, 0x42}

func r270waSSEFrame(t *testing.T, choices []map[string]any) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"id": "chatcmpl-WxAudio9kLm2pQ7", "object": "chat.completion.chunk",
		"created": 1700000000, "model": "gpt-4o-audio-preview", "choices": choices,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func r270waAudioSSE(t *testing.T) []string {
	t.Helper()
	c1, _ := json.Marshal(map[string]any{
		"id":         r270waAudioID,
		"data":       base64.StdEncoding.EncodeToString(r270waAudioRaw1),
		"transcript": "SPOKEN_TRANSCRIPT_TOKEN",
	})
	c2, _ := json.Marshal(map[string]any{
		"data":       base64.StdEncoding.EncodeToString(r270waAudioRaw2),
		"transcript": " tail",
	})
	c4, _ := json.Marshal(map[string]any{"expires_at": r270waAudioExpires})
	return []string{
		r270waSSEFrame(t, []map[string]any{{"index": 0, "delta": map[string]any{"role": "assistant", "audio": json.RawMessage(c1)}}}),
		r270waSSEFrame(t, []map[string]any{{"index": 0, "delta": map[string]any{"audio": json.RawMessage(c2)}}}),
		r270waSSEFrame(t, []map[string]any{{"index": 0, "delta": map[string]any{"content": "Caption text"}, "finish_reason": "stop"}}),
		// 官方流式音频最后一帧常只带 expires_at，且可在 finish_reason 之后到达。
		r270waSSEFrame(t, []map[string]any{{"index": 0, "delta": map[string]any{"audio": json.RawMessage(c4)}}}),
	}
}

func r270waAggregateChatSSE(t *testing.T, frames []string) *ir.Response {
	t.Helper()
	oc, ok := codec.Outbound("chat_completions")
	if !ok {
		t.Fatal("chat_completions outbound not registered")
	}
	sd := oc.NewStreamDecoder()
	var agg ir.Aggregator
	for _, f := range frames {
		evs, err := sd.Feed("", f)
		if err != nil {
			t.Fatalf("Feed: %v", err)
		}
		for _, ev := range evs {
			agg.Add(ev)
		}
	}
	for _, ev := range sd.Finish() {
		agg.Add(ev)
	}
	resp := agg.Response()
	if resp == nil {
		t.Fatal("aggregator returned nil response")
	}
	return resp
}

func r270waStreamNotes(e codec.StreamEncoder) []string {
	if n, ok := e.(interface{ Notes() []string }); ok {
		return n.Notes()
	}
	return nil
}

func TestR270WAChatStreamAudioAggregatesForNonStreamTargets(t *testing.T) {
	resp := r270waAggregateChatSSE(t, r270waAudioSSE(t))
	if resp.Audio == nil {
		t.Fatalf("upstream chat stream delta.audio was dropped before IR aggregation (resp.Audio is nil)")
	}
	wantRaw := append(append([]byte(nil), r270waAudioRaw1...), r270waAudioRaw2...)
	gotRaw, err := base64.StdEncoding.DecodeString(resp.Audio.Data)
	if err != nil || !bytes.Equal(gotRaw, wantRaw) {
		t.Fatalf("aggregated audio bytes mismatch: err=%v got=%x want=%x", err, gotRaw, wantRaw)
	}
	if resp.Audio.ID != r270waAudioID || resp.Audio.ExpiresAt != r270waAudioExpires ||
		resp.Audio.Transcript != r270waAudioTranscript+" tail" {
		t.Fatalf("audio metadata mismatch: %+v", resp.Audio)
	}

	chatIn, _ := codec.Inbound("chat_completions")
	body, notes, err := chatIn.(codec.LossyResponseEncoder).EncodeResponseLossy(resp)
	if err != nil {
		t.Fatalf("chat EncodeResponseLossy: %v", err)
	}
	if strings.Contains(strings.Join(notes, "; "), r270waAudioDropNote) {
		t.Errorf("chat native non-stream projection falsely reported audio drop: %v", notes)
	}
	var chatDoc map[string]any
	if err := json.Unmarshal(body, &chatDoc); err != nil {
		t.Fatal(err)
	}
	msg := chatDoc["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)
	am, ok := msg["audio"].(map[string]any)
	if !ok {
		t.Fatalf("chat non-stream message.audio missing: %s", body)
	}
	wantB64 := base64.StdEncoding.EncodeToString(wantRaw)
	if am["data"] != wantB64 || am["id"] != r270waAudioID ||
		am["transcript"] != r270waAudioTranscript+" tail" || am["expires_at"] != float64(r270waAudioExpires) {
		t.Fatalf("chat message.audio mismatch: %#v", am)
	}

	for _, target := range []string{"anthropic", "responses"} {
		ic, _ := codec.Inbound(target)
		fb, fnotes, err := ic.(codec.LossyResponseEncoder).EncodeResponseLossy(resp)
		if err != nil {
			t.Fatalf("%s EncodeResponseLossy: %v", target, err)
		}
		if !strings.Contains(strings.Join(fnotes, "; "), r270waAudioDropNote) {
			t.Errorf("%s should report audio drop note, got %v", target, fnotes)
		}
		s := string(fb)
		if strings.Contains(s, wantB64) || strings.Contains(s, r270waAudioTranscript) || strings.Contains(s, r270waAudioID) {
			t.Errorf("%s non-stream body leaked audio payload: %s", target, s)
		}
		if !strings.Contains(s, "Caption text") {
			t.Errorf("%s non-stream body lost caption text: %s", target, s)
		}
	}
}

func TestR270WAChatStreamAudioStreamTargetsDropOncePositive(t *testing.T) {
	testAudio := &ir.AudioOutput{
		ID: "audio_secret_stream", Data: "audio_secret_b64_stream",
		ExpiresAt: r270waAudioExpires, Transcript: "secret stream transcript",
	}
	for _, target := range []string{"chat_completions", "anthropic", "responses", "gemini"} {
		ic, ok := codec.Inbound(target)
		if !ok {
			t.Fatalf("inbound %q missing", target)
		}
		e := ic.NewStreamEncoder(nil)
		seq := []ir.Event{
			{Type: ir.EvMessageStart, MessageID: "msg_wx1", Model: "m", Audio: testAudio},
			{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockText}},
			{Type: ir.EvTextDelta, Index: 0, Text: "Caption text"},
			{Type: ir.EvBlockStop, Index: 0},
			{Type: ir.EvMessageDelta, StopReason: ir.StopEndTurn, Audio: testAudio},
			{Type: ir.EvMessageStop},
		}
		var frames []string
		for _, ev := range seq {
			out, err := e.Encode(ev)
			if err != nil {
				t.Fatalf("%s stream encode: %v", target, err)
			}
			for _, f := range out {
				frames = append(frames, string(f))
			}
		}
		for _, f := range e.Finish() {
			frames = append(frames, string(f))
		}
		notes := strings.Join(r270waStreamNotes(e), "\n")
		if n := strings.Count(notes, r270waAudioDropNote); n != 1 {
			t.Errorf("%s expected exactly 1 audio drop note, got %d: %v", target, n, notes)
		}
		all := strings.Join(frames, "\n") + "\n" + notes
		if strings.Contains(all, "audio_secret_b64_stream") || strings.Contains(all, "secret stream transcript") {
			t.Errorf("%s leaked audio payload into stream or notes", target)
		}
		if !strings.Contains(strings.Join(frames, "\n"), "Caption text") {
			t.Errorf("%s lost caption text in stream", target)
		}
	}
}

func TestR270WAChatStreamWithoutAudioPositive(t *testing.T) {
	frames := []string{
		r270waSSEFrame(t, []map[string]any{{"index": 0, "delta": map[string]any{"role": "assistant", "content": "Plain text"}}}),
		r270waSSEFrame(t, []map[string]any{{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}}),
	}
	resp := r270waAggregateChatSSE(t, frames)
	if resp.Audio != nil {
		t.Fatalf("unexpected audio on plain text stream: %+v", resp.Audio)
	}
	chatIn, _ := codec.Inbound("chat_completions")
	body, notes, err := chatIn.(codec.LossyResponseEncoder).EncodeResponseLossy(resp)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), `"audio"`) || strings.Contains(strings.Join(notes, "; "), r270waAudioDropNote) {
		t.Fatalf("plain text stream produced audio field or drop note: body=%s notes=%v", body, notes)
	}
}
