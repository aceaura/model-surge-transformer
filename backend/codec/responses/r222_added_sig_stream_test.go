package responses

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/bridge"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// r222BridgeResponsesStream 把上游 Responses SSE 经 Responses->Responses 流桥后返回客户端事件列表。
func r222BridgeResponsesStream(t *testing.T, upstreamSSE string) ([]map[string]any, []string) {
	t.Helper()
	dec := outboundCodec{}.NewStreamDecoder()
	enc := inboundCodec{}.NewStreamEncoder(nil)
	br := bridge.New(dec, enc)
	var rawOut bytes.Buffer
	sc := codec.NewFrameScanner(strings.NewReader(upstreamSSE))
	for sc.Scan() {
		f := sc.Frame()
		frames, err := br.Feed(f.Event, f.Data)
		if err != nil {
			t.Fatalf("bridge feed: %v", err)
		}
		for _, fr := range frames {
			rawOut.Write(fr)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("upstream scan: %v", err)
	}
	for _, fr := range br.Finish() {
		rawOut.Write(fr)
	}
	var events []map[string]any
	csc := codec.NewFrameScanner(bytes.NewReader(rawOut.Bytes()))
	for csc.Scan() {
		f := csc.Frame()
		if strings.TrimSpace(f.Data) == "" || strings.TrimSpace(f.Data) == "[DONE]" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(f.Data), &m); err != nil {
			t.Fatalf("client frame json: %v data=%s", err, f.Data)
		}
		events = append(events, m)
	}
	var notes []string
	if sn, ok := enc.(codec.StreamNotes); ok {
		notes = append(notes, sn.Notes()...)
	}
	return events, notes
}

func r222ReasoningItemsByEvent(events []map[string]any, evType string) []map[string]any {
	var out []map[string]any
	for _, e := range events {
		if e["type"] != evType {
			continue
		}
		if item, ok := e["item"].(map[string]any); ok && item["type"] == "reasoning" {
			out = append(out, item)
		}
	}
	return out
}

func r222CompletedReasoning(events []map[string]any) []map[string]any {
	for _, e := range events {
		if e["type"] != "response.completed" {
			continue
		}
		resp, _ := e["response"].(map[string]any)
		output, _ := resp["output"].([]any)
		var out []map[string]any
		for _, o := range output {
			if m, ok := o.(map[string]any); ok && m["type"] == "reasoning" {
				out = append(out, m)
			}
		}
		return out
	}
	return nil
}

// 上游在 output_item.added 一次性给出 encrypted_content、done/completed 不再重复
// （解码器对此形态只发带初始签名的 EvBlockStart，不再补发 EvSigDelta）。
func r222AddedOnlySigSSE(sig string) string {
	itemAdded := fmt.Sprintf(`{"type":"reasoning","id":"rs_1","summary":[],"encrypted_content":%q}`, sig)
	itemPlain := `{"type":"reasoning","id":"rs_1","status":"completed","summary":[{"type":"summary_text","text":"think"}]}`
	lines := []string{
		`{"type":"response.created","response":{"id":"resp_r222","object":"response","created_at":1700000000,"model":"gpt-5","status":"in_progress","output":[],"parallel_tool_calls":true,"tool_choice":"auto"}}`,
		fmt.Sprintf(`{"type":"response.output_item.added","output_index":0,"item":%s}`, itemAdded),
		`{"type":"response.reasoning_summary_part.added","item_id":"rs_1","output_index":0,"summary_index":0,"part":{"type":"summary_text","text":""}}`,
		`{"type":"response.reasoning_summary_text.delta","item_id":"rs_1","output_index":0,"summary_index":0,"delta":"think"}`,
		`{"type":"response.reasoning_summary_text.done","item_id":"rs_1","output_index":0,"summary_index":0,"text":"think"}`,
		`{"type":"response.reasoning_summary_part.done","item_id":"rs_1","output_index":0,"summary_index":0,"part":{"type":"summary_text","text":"think"}}`,
		fmt.Sprintf(`{"type":"response.output_item.done","output_index":0,"item":%s}`, itemPlain),
		fmt.Sprintf(`{"type":"response.completed","response":{"id":"resp_r222","object":"response","created_at":1700000000,"model":"gpt-5","status":"completed","output":[%s],"parallel_tool_calls":true,"tool_choice":"auto"}}`, itemPlain),
	}
	return "data: " + strings.Join(lines, "\n\ndata: ") + "\n\n"
}

func TestR222StreamBridgeAddedOnlyEncryptedContentSurvives(t *testing.T) {
	const sig = "gAAAA_added_only_ciphertext_9f8e7d"
	events, notes := r222BridgeResponsesStream(t, r222AddedOnlySigSSE(sig))

	added := r222ReasoningItemsByEvent(events, "response.output_item.added")
	if len(added) != 1 {
		t.Fatalf("want 1 reasoning output_item.added, got %d", len(added))
	}
	if got := added[0]["encrypted_content"]; got != sig {
		t.Errorf("output_item.added encrypted_content = %v, want %q", got, sig)
	}

	done := r222ReasoningItemsByEvent(events, "response.output_item.done")
	if len(done) != 1 {
		t.Fatalf("want 1 reasoning output_item.done, got %d", len(done))
	}
	if got := done[0]["encrypted_content"]; got != sig {
		t.Errorf("output_item.done encrypted_content = %v, want %q (notes=%v)", got, sig, notes)
	}

	completed := r222CompletedReasoning(events)
	if len(completed) != 1 {
		t.Fatalf("want 1 reasoning item in response.completed, got %d", len(completed))
	}
	if got := completed[0]["encrypted_content"]; got != sig {
		t.Errorf("response.completed encrypted_content = %v, want %q", got, sig)
	}
}

// 缺陷对照：EvBlockStart 骨架上的异族签名同样不得泄漏进 encrypted_content，且丢弃时必须像
// EvSigDelta 与非流路径一样给出 family note（pre-fix 不泄漏但静默丢、note 为 nil）。
func TestR222StreamEncoderForeignStartSignatureNoteParity(t *testing.T) {
	enc := inboundCodec{}.NewStreamEncoder(nil)
	encodeEvent(t, enc, ir.Event{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{
		Type: ir.BlockThinking,
		Thinking: &ir.Thinking{
			Signature:     "sig-a",
			SignatureFrom: "anthropic",
			ItemID:        "rs_foreign",
		},
	}})
	frames := append(encodeEvent(t, enc, ir.Event{Type: ir.EvBlockStop, Index: 0}), enc.Finish()...)
	if s := string(joinFrames(frames)); strings.Contains(s, "sig-a") {
		t.Errorf("foreign start signature leaked into encrypted_content: %s", s)
	}
	notes := encoderNotes(t, enc)
	if len(notes) != 1 || !strings.Contains(notes[0], "own protocol family") {
		t.Errorf("foreign start signature dropped silently: notes = %#v, want one family note", notes)
	}
}

// 正控 1：同一 reasoning 密文在非流响应编解码路径本来就保留（流非流不一致的对照基准）。
func TestR222NonStreamEncryptedContentParityControl(t *testing.T) {
	const sig = "gAAAA_added_only_ciphertext_9f8e7d"
	body := `{"id":"resp_r222","object":"response","created_at":1700000000,"model":"gpt-5","status":"completed","output":[{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"think"}],"encrypted_content":"` + sig + `"}],"parallel_tool_calls":true,"tool_choice":"auto"}`
	resp, err := outboundCodec{}.DecodeResponse([]byte(body))
	if err != nil {
		t.Fatalf("decode nonstream: %v", err)
	}
	out, err := inboundCodec{}.EncodeResponse(resp)
	if err != nil {
		t.Fatalf("encode nonstream: %v", err)
	}
	if !strings.Contains(string(out), sig) {
		t.Fatalf("nonstream encrypted_content missing: %s", out)
	}
}

// 正控 2：done-only 密文（既有 EvSigDelta 路径）保持原行为。
func TestR222StreamBridgeDoneOnlyEncryptedContentControl(t *testing.T) {
	const sig = "gAAAA_done_only_ciphertext"
	itemAdded := `{"type":"reasoning","id":"rs_1","summary":[]}`
	itemDone := fmt.Sprintf(`{"type":"reasoning","id":"rs_1","status":"completed","summary":[],"encrypted_content":%q}`, sig)
	raw := "data: {\"type\":\"response.created\",\"response\":{\"id\":\"r1\",\"object\":\"response\",\"created_at\":1700000000,\"model\":\"gpt-5\",\"status\":\"in_progress\",\"output\":[]}}\n\n" +
		"data: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":" + itemAdded + "}\n\n" +
		"data: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":" + itemDone + "}\n\n" +
		"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"r1\",\"object\":\"response\",\"created_at\":1700000000,\"model\":\"gpt-5\",\"status\":\"completed\",\"output\":[" + itemDone + "]}}\n\n"
	events, _ := r222BridgeResponsesStream(t, raw)
	done := r222ReasoningItemsByEvent(events, "response.output_item.done")
	if len(done) != 1 || done[0]["encrypted_content"] != sig {
		t.Fatalf("done-only encrypted_content lost: %#v", done)
	}
	completed := r222CompletedReasoning(events)
	if len(completed) != 1 || completed[0]["encrypted_content"] != sig {
		t.Fatalf("done-only completed encrypted_content lost: %#v", completed)
	}
}

// 正控 3：外族签名经 EvSigDelta 仍按既有口径拦截并记一条 family note。
func TestR222StreamEncoderForeignSigDeltaControl(t *testing.T) {
	enc := inboundCodec{}.NewStreamEncoder(nil)
	encodeEvent(t, enc, ir.Event{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{
		Type: ir.BlockThinking, Thinking: &ir.Thinking{},
	}})
	encodeEvent(t, enc, ir.Event{Type: ir.EvSigDelta, Index: 0, Text: "sig-a", SignatureFrom: "anthropic"})
	frames := append(encodeEvent(t, enc, ir.Event{Type: ir.EvBlockStop, Index: 0}), enc.Finish()...)
	if s := string(joinFrames(frames)); strings.Contains(s, "sig-a") {
		t.Errorf("foreign signature leaked into the stream: %s", s)
	}
	notes := encoderNotes(t, enc)
	if len(notes) != 1 || !strings.Contains(notes[0], "own protocol family") {
		t.Errorf("notes = %#v, want one family note", notes)
	}
}

// 正控 4：无初始签名时同族 EvSigDelta 照常累积。
func TestR222StreamEncoderSigDeltaOnlyControl(t *testing.T) {
	enc := inboundCodec{}.NewStreamEncoder(nil)
	encodeEvent(t, enc, ir.Event{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{
		Type: ir.BlockThinking, Thinking: &ir.Thinking{},
	}})
	encodeEvent(t, enc, ir.Event{Type: ir.EvSigDelta, Index: 0, Text: "gAAAA-d1", SignatureFrom: Name})
	encodeEvent(t, enc, ir.Event{Type: ir.EvSigDelta, Index: 0, Text: "-d2", SignatureFrom: Name})
	frames := append(encodeEvent(t, enc, ir.Event{Type: ir.EvBlockStop, Index: 0}), enc.Finish()...)
	if s := string(joinFrames(frames)); !strings.Contains(s, "gAAAA-d1-d2") {
		t.Errorf("sig delta accumulation broken: %s", s)
	}
}
