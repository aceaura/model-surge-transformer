package bridge_test

import (
	"reflect"
	"strings"
	"testing"

	transformer "github.com/aceaura/model-surge-transformer/backend"
	"github.com/aceaura/model-surge-transformer/backend/bridge"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

type streamNotesIface interface {
	Notes() []string
}

type streamDiagnosticsIface interface {
	Diagnostics() []codec.Diagnostic
}

func feedTFrames(t *testing.T, s *bridge.Stream, frames [][2]string) string {
	t.Helper()
	var sb strings.Builder
	for _, f := range frames {
		out, err := s.Feed(f[0], f[1])
		if err != nil {
			t.Fatalf("Feed(%s) error: %v", f[0], err)
		}
		for _, b := range out {
			sb.Write(b)
		}
	}
	for _, b := range s.Finish() {
		sb.Write(b)
	}
	return sb.String()
}

// TestR225BridgeStreamNotesPositiveControl 是正控：既有 Feed/Finish/TerminalInfo 行为正常。
func TestR225BridgeStreamNotesPositiveControl(t *testing.T) {
	oc, ok := codec.Outbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("anthropic outbound not registered")
	}
	ic, ok := codec.Inbound(codec.ProtocolChatCompletions)
	if !ok {
		t.Fatal("chat_completions inbound not registered")
	}
	s := bridge.New(oc.NewStreamDecoder(), ic.NewStreamEncoder(&ir.Request{Model: "gpt-test", Stream: true}))
	frames := [][2]string{
		{"message_start", `{"type":"message_start","message":{"id":"msg_ctrl","type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":10,"output_tokens":1}}}`},
		{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello control"}}`},
		{"content_block_stop", `{"type":"content_block_stop","index":0}`},
		{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}}`},
		{"message_stop", `{"type":"message_stop"}`},
	}
	wire := feedTFrames(t, s, frames)
	if !strings.Contains(wire, "hello control") || !strings.Contains(wire, "data: [DONE]") {
		t.Fatalf("unexpected client wire: %s", wire)
	}
	if s.TerminalInfo().State != ir.TerminalCompleted {
		t.Fatalf("TerminalInfo state = %s, want completed", s.TerminalInfo().State)
	}
}

// TestR225BridgeStreamNotesConvergesBothSides 验证 bridge.Stream 在流末汇聚解码侧与编码侧
// 双方的 StreamNotes，并经 Diagnostics() 产出 StageStream 结构化诊断。
func TestR225BridgeStreamNotesConvergesBothSides(t *testing.T) {
	oc, _ := codec.Outbound(codec.ProtocolAnthropic)
	ic, _ := codec.Inbound(codec.ProtocolChatCompletions)
	s := bridge.New(oc.NewStreamDecoder(), ic.NewStreamEncoder(&ir.Request{Model: "gpt-test", Stream: true}))
	s.SetProtocols(codec.ProtocolAnthropic, codec.ProtocolChatCompletions)

	ns, ok := any(s).(streamNotesIface)
	if !ok {
		t.Fatalf("bridge.Stream must implement Notes() []string (F-08, design §16.8.3)")
	}
	ds, ok := any(s).(streamDiagnosticsIface)
	if !ok {
		t.Fatalf("bridge.Stream must implement Diagnostics() []codec.Diagnostic (F-08, design §16.8.3)")
	}

	frames := [][2]string{
		{"message_start", `{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":20,"cache_creation_input_tokens":6,"cache_creation":{"ephemeral_5m_input_tokens":4,"ephemeral_1h_input_tokens":2},"output_tokens":1}}}`},
		{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"server_tool_use","id":"srv1","name":"web_search","input":{}}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"query\":\"q\"}"}}`},
		{"content_block_stop", `{"type":"content_block_stop","index":0}`},
		{"content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"hello world"}}`},
		{"content_block_stop", `{"type":"content_block_stop","index":1}`},
		{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"weird_new_reason"},"usage":{"output_tokens":12}}`},
		{"message_stop", `{"type":"message_stop"}`},
	}
	var wire strings.Builder
	for _, f := range frames[:len(frames)-2] {
		out, err := s.Feed(f[0], f[1])
		if err != nil {
			t.Fatalf("Feed: %v", err)
		}
		for _, b := range out {
			wire.Write(b)
		}
	}
	// 流中途调用 Notes() 不得抽干或破坏编码器内部 usage（Chat/Responses 编码器 Notes() 会重置 e.usage）。
	_ = ns.Notes()
	for _, f := range frames[len(frames)-2:] {
		out, err := s.Feed(f[0], f[1])
		if err != nil {
			t.Fatalf("Feed tail: %v", err)
		}
		for _, b := range out {
			wire.Write(b)
		}
	}
	for _, b := range s.Finish() {
		wire.Write(b)
	}
	ws := wire.String()
	if !strings.Contains(ws, "hello world") || !strings.Contains(ws, "data: [DONE]") {
		t.Fatalf("client wire missing text or DONE: %s", ws)
	}
	if !strings.Contains(ws, `"prompt_tokens":26`) || !strings.Contains(ws, `"completion_tokens":12`) {
		t.Fatalf("client wire usage corrupted by mid-stream Notes() call: %s", ws)
	}

	notes := ns.Notes()
	for _, want := range []string{"weird_new_reason", "server-side tool call(s)", "cache-creation TTL details"} {
		found := false
		for _, n := range notes {
			if strings.Contains(n, want) {
				found = true
			}
		}
		if !found {
			t.Errorf("bridge Notes() missing expected note containing %q; got %q", want, notes)
		}
	}
	if !reflect.DeepEqual(notes, ns.Notes()) {
		t.Errorf("repeated Notes() calls must be idempotent after stream end: %q vs %q", notes, ns.Notes())
	}
	if len(notes) > 0 {
		notes[0] = "MUTATED"
		if ns.Notes()[0] == "MUTATED" {
			t.Errorf("Notes() must return a defensive copy")
		}
	}

	diags := ds.Diagnostics()
	if len(diags) == 0 {
		t.Fatalf("Diagnostics() empty despite %d notes", len(ns.Notes()))
	}
	sawLoss := false
	for _, d := range diags {
		if d.Stage != codec.StageStream || d.From != codec.ProtocolAnthropic || d.To != codec.ProtocolChatCompletions {
			t.Errorf("diagnostic stage/from/to mismatch: %+v", d)
		}
		if d.Severity == codec.SeverityLoss {
			sawLoss = true
		}
	}
	if !sawLoss {
		t.Errorf("expected at least one loss diagnostic from dropped server tool, got %+v", diags)
	}
	h := s.Health()
	if h.UpstreamProtocol != codec.ProtocolAnthropic || h.ClientProtocol != codec.ProtocolChatCompletions || !h.Finished {
		t.Errorf("Health() protocols/finished mismatch: %+v", h)
	}
}

// TestR225NewBridgeRecordsProtocolsForDiagnostics 验证门面 NewBridge 把两端协议名记入桥，
// 使 Health() 与 Diagnostics() 的 From/To 非空且方向正确。
func TestR225NewBridgeRecordsProtocolsForDiagnostics(t *testing.T) {
	tr, err := transformer.New()
	if err != nil {
		t.Fatalf("transformer.New: %v", err)
	}
	// in 为客户端入口协议，out 为上游出站协议：上游 anthropic、客户端 chat_completions。
	s, err := tr.NewBridge(codec.ProtocolChatCompletions, codec.ProtocolAnthropic, &ir.Request{Model: "gpt-test", Stream: true})
	if err != nil {
		t.Fatalf("NewBridge: %v", err)
	}
	ds, ok := any(s).(streamDiagnosticsIface)
	if !ok {
		t.Fatalf("bridge.Stream must implement Diagnostics() []codec.Diagnostic")
	}
	frames := [][2]string{
		{"message_start", `{"type":"message_start","message":{"id":"msg_nb","type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":5,"output_tokens":1}}}`},
		{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`},
		{"content_block_stop", `{"type":"content_block_stop","index":0}`},
		{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"weird_new_reason"},"usage":{"output_tokens":3}}`},
		{"message_stop", `{"type":"message_stop"}`},
	}
	_ = feedTFrames(t, s, frames)
	h := s.Health()
	if h.UpstreamProtocol != codec.ProtocolAnthropic || h.ClientProtocol != codec.ProtocolChatCompletions {
		t.Fatalf("NewBridge Health protocols = up:%q client:%q, want up:anthropic client:chat_completions", h.UpstreamProtocol, h.ClientProtocol)
	}
	diags := ds.Diagnostics()
	if len(diags) == 0 {
		t.Fatal("NewBridge Diagnostics() empty despite upstream loss note")
	}
	for _, d := range diags {
		if d.From != codec.ProtocolAnthropic || d.To != codec.ProtocolChatCompletions || d.Stage != codec.StageStream {
			t.Fatalf("unexpected diagnostic From/To/Stage: %+v", d)
		}
	}
}
