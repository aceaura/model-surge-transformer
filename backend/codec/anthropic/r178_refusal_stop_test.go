package anthropic

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/bridge"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r178BridgeStream(t *testing.T, upstream string) string {
	t.Helper()
	chatOut, _ := codec.Outbound("chat_completions")
	antIn, _ := codec.Inbound("anthropic")
	ireq, err := antIn.DecodeRequest([]byte(`{"model":"claude-test","max_tokens":100,"messages":[{"role":"user","content":"hi"}],"stream":true}`))
	if err != nil {
		t.Fatal(err)
	}
	br := bridge.New(chatOut.NewStreamDecoder(), antIn.NewStreamEncoder(ireq))
	var sb strings.Builder
	sc := codec.NewFrameScanner(strings.NewReader(upstream))
	for sc.Scan() {
		f := sc.Frame()
		frames, err := br.Feed(f.Event, f.Data)
		if err != nil {
			t.Fatalf("Feed: %v", err)
		}
		for _, fr := range frames {
			sb.Write(fr)
			sb.WriteString("\n\n")
		}
	}
	for _, fr := range br.Finish() {
		sb.Write(fr)
		sb.WriteString("\n\n")
	}
	return sb.String()
}

func r178LastDeltaStopReason(raw string) string {
	var sr string
	for _, line := range strings.Split(raw, "\n") {
		if strings.HasPrefix(line, "data: ") && strings.Contains(line, `"message_delta"`) {
			var m map[string]any
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &m); err == nil {
				if d, ok := m["delta"].(map[string]any); ok {
					sr, _ = d["stop_reason"].(string)
				}
			}
		}
	}
	return sr
}

func TestR178NonStreamRefusalWithEndTurnOrEmpty(t *testing.T) {
	for _, sr := range []ir.StopReason{ir.StopEndTurn, ""} {
		resp := &ir.Response{ID: "msg_1", Model: "gpt-4o", StopReason: sr, Content: []ir.Block{{Type: ir.BlockRefusal, Text: "I cannot help"}}}
		for _, fn := range []func(*ir.Response) ([]byte, error){EncodeResponse, func(r *ir.Response) ([]byte, error) { b, _, e := (inboundCodec{}).EncodeResponseLossy(r); return b, e }} {
			b, err := fn(resp)
			if err != nil {
				t.Fatal(err)
			}
			var m map[string]any
			json.Unmarshal(b, &m)
			if m["stop_reason"] != "refusal" {
				t.Errorf("nonstream sr=%q stop_reason=%v, want refusal", sr, m["stop_reason"])
			}
		}
	}
}

func TestR178NonStreamRefusalKeepsStrongerReasonsAndPlainTextUnchanged(t *testing.T) {
	r := &ir.Response{StopReason: ir.StopMaxTokens, Content: []ir.Block{{Type: ir.BlockRefusal, Text: "partial"}}}
	b, _ := EncodeResponse(r)
	var m map[string]any
	json.Unmarshal(b, &m)
	if m["stop_reason"] != "max_tokens" {
		t.Errorf("max_tokens must win over refusal, got %v", m["stop_reason"])
	}
	plain := &ir.Response{StopReason: ir.StopEndTurn, Content: []ir.Block{{Type: ir.BlockText, Text: "ok"}}}
	b, _ = EncodeResponse(plain)
	json.Unmarshal(b, &m)
	if m["stop_reason"] != "end_turn" {
		t.Errorf("plain end_turn must stay end_turn, got %v", m["stop_reason"])
	}
}

func TestR178StreamChatRefusalStopToAnthropicBridge(t *testing.T) {
	up := "data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"gpt-4o\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"refusal\":\"I cannot help with that.\"},\"finish_reason\":null}]}\n\n" +
		"data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"gpt-4o\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
		"data: [DONE]\n\n"
	raw := r178BridgeStream(t, up)
	if sr := r178LastDeltaStopReason(raw); sr != "refusal" {
		t.Errorf("stream stop_reason=%q want refusal\n%s", sr, raw)
	}
	if !strings.Contains(raw, "I cannot help with that.") {
		t.Errorf("refusal text lost: %s", raw)
	}
}

func TestR178StreamRefusalSurvivesNotesDrainAndFallbackStop(t *testing.T) {
	// 路径1：EvBlockStart 后先 Notes() 抽干，再 EvMessageDelta(StopEndTurn)
	se := newStreamEncoder()
	if _, err := se.Encode(ir.Event{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockRefusal, Text: "no"}}); err != nil {
		t.Fatal(err)
	}
	_ = se.Notes()
	out, err := se.Encode(ir.Event{Type: ir.EvMessageDelta, StopReason: ir.StopEndTurn})
	if err != nil {
		t.Fatal(err)
	}
	joined := string(mustJoinR178(out)) + string(mustJoinR178(se.Finish()))
	if !strings.Contains(joined, `"stop_reason":"refusal"`) {
		t.Errorf("after Notes() drain stop_reason not refusal: %s", joined)
	}

	// 路径2：仅 EvBlockStart(BlockRefusal) 后 Finish() 兜底
	se2 := newStreamEncoder()
	se2.Encode(ir.Event{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockRefusal, Text: "no"}})
	out2 := se2.Finish()
	if !strings.Contains(string(mustJoinR178(out2)), `"stop_reason":"refusal"`) {
		t.Errorf("Finish fallback stop_reason not refusal: %s", string(mustJoinR178(out2)))
	}
}

func mustJoinR178(frames [][]byte) []byte {
	var sb strings.Builder
	for _, f := range frames {
		sb.Write(f)
		sb.WriteByte('\n')
	}
	return []byte(sb.String())
}
