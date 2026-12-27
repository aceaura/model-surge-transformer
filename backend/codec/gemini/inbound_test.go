package gemini

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestGeminiInboundRegisteredAlongsideOutbound(t *testing.T) {
	in, ok := codec.Inbound(Name)
	if !ok || in.Name() != Name {
		t.Fatalf("gemini inbound must be registered: ok=%v", ok)
	}
	if out, ok := codec.Outbound(Name); !ok || out.Name() != Name {
		t.Fatalf("gemini outbound must remain registered")
	}
	if _, ok := interface{}(in).(codec.LossyResponseEncoder); !ok {
		t.Fatal("gemini inbound should implement LossyResponseEncoder")
	}
	if _, ok := in.NewStreamEncoder(nil).(codec.StreamNotes); !ok {
		t.Fatal("gemini inbound stream encoder should implement StreamNotes")
	}
}

func TestGeminiInboundDecodeRequestToolChoiceAndThinking(t *testing.T) {
	cases := []struct {
		name      string
		body      string
		wantMode  ir.ToolChoiceMode
		wantName  string
		wantTools []string
	}{
		{"auto", `{"toolConfig":{"functionCallingConfig":{"mode":"AUTO","allowedFunctionNames":["a"]}},"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`, ir.ToolChoiceAuto, "", []string{"a"}},
		{"any-single", `{"toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":["grep"]}},"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`, ir.ToolChoiceTool, "grep", nil},
		{"any-multi", `{"toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":["a","b"]}},"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`, ir.ToolChoiceAny, "", []string{"a", "b"}},
		{"none", `{"toolConfig":{"functionCallingConfig":{"mode":"NONE"}},"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`, ir.ToolChoiceNone, "", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := DecodeRequest([]byte(tc.body))
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			if req.ToolChoice == nil || req.ToolChoice.Mode != tc.wantMode || req.ToolChoice.Name != tc.wantName {
				t.Fatalf("toolChoice = %+v, want mode=%s name=%s", req.ToolChoice, tc.wantMode, tc.wantName)
			}
			if strings.Join(req.ToolChoice.AllowedTools, ",") != strings.Join(tc.wantTools, ",") {
				t.Fatalf("allowedTools = %v, want %v", req.ToolChoice.AllowedTools, tc.wantTools)
			}
		})
	}

	// thinkingBudget: 0 是明确关闭；-1 是模型自动预算；正数是显式预算。
	for _, tc := range []struct {
		cfg  string
		off  bool
		on   bool
		budg int
	}{
		{`{"thinkingConfig":{"thinkingBudget":0}}`, true, false, 0},
		{`{"thinkingConfig":{"thinkingBudget":-1}}`, false, true, -1},
		{`{"thinkingConfig":{"thinkingBudget":4096}}`, false, true, 4096},
		{`{}`, false, false, 0},
	} {
		body := `{"generationConfig":` + tc.cfg + `,"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`
		req, err := DecodeRequest([]byte(body))
		if err != nil {
			t.Fatalf("decode %s: %v", tc.cfg, err)
		}
		if tc.off && (req.Thinking == nil || !req.Thinking.Off()) {
			t.Fatalf("%s: expected Thinking Off, got %+v", tc.cfg, req.Thinking)
		}
		if !tc.off && !tc.on && req.Thinking != nil {
			t.Fatalf("%s: silent thinking must stay nil, got %+v", tc.cfg, req.Thinking)
		}
		if tc.on && (req.Thinking == nil || !req.Thinking.On() || req.Thinking.BudgetTokens != tc.budg) {
			t.Fatalf("%s: expected budget %d on, got %+v", tc.cfg, tc.budg, req.Thinking)
		}
	}
}

func TestGeminiInboundToolPairingAndThoughtSignature(t *testing.T) {
	body := []byte(`{
	  "model":"gemini-test",
	  "systemInstruction":{"parts":[{"text":"sys"}]},
	  "contents":[
	    {"role":"user","parts":[{"text":"go"}]},
	    {"role":"model","parts":[
	      {"thought":true,"text":"think","thoughtSignature":"sig-think"},
	      {"functionCall":{"name":"f","args":{"x":1}},"thoughtSignature":"sig-call"}
	    ]},
	    {"role":"user","parts":[{"functionResponse":{"name":"f","response":{"output":"ok"}}}]}
	  ]
	}`)
	req, err := DecodeRequest(body)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if req.Model != "gemini-test" || len(req.System) != 1 || req.System[0].Text != "sys" {
		t.Fatalf("model/system = %q/%+v", req.Model, req.System)
	}
	var think *ir.Thinking
	var use *ir.ToolUse
	var res *ir.ToolResult
	for _, m := range req.Messages {
		for _, b := range m.Content {
			switch {
			case b.Thinking != nil:
				think = b.Thinking
			case b.ToolUse != nil:
				use = b.ToolUse
			case b.ToolResult != nil:
				res = b.ToolResult
			}
		}
	}
	if think == nil || think.Signature != "sig-think" || think.SignatureFrom != Name {
		t.Fatalf("thinking sig = %+v", think)
	}
	if use == nil || use.Signature != "sig-call" || use.SignatureFrom != Name || use.ID == "" {
		t.Fatalf("tool use = %+v", use)
	}
	if res == nil || res.ToolUseID != use.ID || string(geminiMustJSON(t, res.Content)) == "" {
		t.Fatalf("tool result pairing = %+v", res)
	}
	if geminiTestText(res.Content) != "ok" || res.IsError {
		t.Fatalf("tool result content = %+v", res)
	}
}

func geminiTestText(blocks []ir.Block) string {
	var s string
	for _, b := range blocks {
		s += b.Text
	}
	return s
}

func geminiMustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestGeminiInboundOpaquePartVerbatimRoundTrip(t *testing.T) {
	rawPart := `{"executableCode":{"language":"PYTHON","code":"print(1)"},"customExt":{"k":1}}`
	body := `{"model":"m","contents":[{"role":"user","parts":[{"text":"run"},` + rawPart + `]}]}`
	req, err := DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	var opq *ir.Opaque
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.Type == ir.BlockOpaque && b.Opaque != nil {
				opq = b.Opaque
			}
		}
	}
	if opq == nil || opq.From != Name || string(opq.Body) != rawPart {
		t.Fatalf("opaque = %+v, want raw part preserved", opq)
	}
	out, err := (outboundCodec{}).EncodeRequest(req)
	if err != nil {
		t.Fatalf("outbound encode: %v", err)
	}
	if !strings.Contains(string(out), `"executableCode"`) || !strings.Contains(string(out), `"customExt"`) {
		t.Fatalf("opaque part not emitted verbatim on gemini outbound: %s", out)
	}
}

func TestGeminiInboundResponseRoundTripAndByteParity(t *testing.T) {
	resp := &ir.Response{
		ID: "resp-1", Model: "gemini-test", StopReason: ir.StopEndTurn,
		ServiceTier: "default",
		Usage:       ir.Usage{InputTokens: 70, CacheReadTokens: 30, OutputTokens: 40, ReasoningTokens: 10},
		Content: []ir.Block{
			{Type: ir.BlockThinking, Thinking: &ir.Thinking{Text: "reason", Signature: "sig1", SignatureFrom: Name}},
			{Type: ir.BlockText, Text: "answer", Citations: []ir.Citation{{URL: "https://example.com/a"}}},
		},
	}
	c := inboundCodec{}
	body, notes, err := c.EncodeResponseLossy(resp)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	plain, err := c.EncodeResponse(resp)
	if err != nil || !bytes.Equal(body, plain) {
		t.Fatalf("EncodeResponse must equal EncodeResponseLossy body: %v", err)
	}
	if len(notes) != 0 {
		t.Fatalf("unexpected loss notes on native roundtrip: %v", notes)
	}

	got, gnotes, err := (outboundCodec{}).DecodeResponseLossy(body)
	if err != nil {
		t.Fatalf("decode back: %v", err)
	}
	if len(gnotes) != 0 {
		t.Fatalf("unexpected decode notes: %v", gnotes)
	}
	if got.StopReason != ir.StopEndTurn || got.Model != "gemini-test" || got.ID != "resp-1" {
		t.Fatalf("meta = %+v", got)
	}
	if got.Usage.InputTokens != 70 || got.Usage.CacheReadTokens != 30 ||
		got.Usage.OutputTokens != 40 || got.Usage.ReasoningTokens != 10 {
		t.Fatalf("usage = %+v", got.Usage)
	}
	if got.ServiceTier != "standard" {
		t.Fatalf("service tier = %q, want standard", got.ServiceTier)
	}
	var sawThink, sawText bool
	for _, b := range got.Content {
		if b.Type == ir.BlockThinking && b.Thinking != nil {
			sawThink = b.Thinking.Text == "reason" && b.Thinking.Signature == "sig1"
		}
		if b.Type == ir.BlockText {
			sawText = b.Text == "answer"
		}
	}
	if !sawThink || !sawText {
		t.Fatalf("content not round-tripped: %+v", got.Content)
	}
}

func TestGeminiInboundStreamRoundTripAndNotesPurity(t *testing.T) {
	in, _ := codec.Inbound(Name)
	enc := in.NewStreamEncoder(nil)
	events := []ir.Event{
		{Type: ir.EvMessageStart, MessageID: "r1", Model: "gemini-test",
			Usage: &ir.Usage{InputTokens: 50, CacheReadTokens: 10}},
		{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockThinking}},
		{Type: ir.EvThinkingDelta, Index: 0, Text: "think"},
		{Type: ir.EvSigDelta, Index: 0, Text: "sig-s", SignatureFrom: Name},
		{Type: ir.EvBlockStop, Index: 0},
		{Type: ir.EvBlockStart, Index: 1, Block: &ir.Block{Type: ir.BlockToolUse,
			ToolUse: &ir.ToolUse{ID: "call_7", Name: "grep", Signature: "tsig", SignatureFrom: Name}}},
		{Type: ir.EvToolInput, Index: 1, Text: `{"pattern":`},
		{Type: ir.EvToolInput, Index: 1, Text: `"TODO"}`},
		{Type: ir.EvBlockStop, Index: 1},
		{Type: ir.EvMessageDelta, StopReason: ir.StopToolUse, ServiceTier: "flex",
			Usage: &ir.Usage{OutputTokens: 30, ReasoningTokens: 5}},
		{Type: ir.EvMessageStop},
	}
	var raw bytes.Buffer
	toolFrameAt := -1
	frameNo := 0
	for _, ev := range events {
		fs, err := enc.Encode(ev)
		if err != nil {
			t.Fatalf("encode %v: %v", ev.Type, err)
		}
		for _, f := range fs {
			raw.Write(f)
			if bytes.Contains(f, []byte(`"functionCall"`)) {
				toolFrameAt = frameNo
			}
			frameNo++
		}
		if ev.Type == ir.EvToolInput && toolFrameAt >= 0 {
			t.Fatal("functionCall must not be emitted before args are complete")
		}
	}
	for _, f := range enc.Finish() {
		raw.Write(f)
	}
	fin := enc.Finish()
	if len(fin) != 0 {
		t.Fatal("Finish must be idempotent")
	}
	if n := bytes.Count(raw.Bytes(), []byte(`"finishReason"`)); n != 1 {
		t.Fatalf("finishReason count = %d, want 1:\n%s", n, raw.String())
	}

	n1 := streamNotesOf(t, enc)
	n2 := streamNotesOf(t, enc)
	if strings.Join(n1, "|") != strings.Join(n2, "|") {
		t.Fatalf("Notes() must be pure: %v vs %v", n1, n2)
	}

	oc, _ := codec.Outbound(Name)
	dec := oc.NewStreamDecoder()
	sc := codec.NewFrameScanner(bytes.NewReader(raw.Bytes()))
	var agg ir.Aggregator
	for sc.Scan() {
		fr := sc.Frame()
		evs, err := dec.Feed(fr.Event, fr.Data)
		if err != nil {
			t.Fatalf("decode feed: %v", err)
		}
		for _, e := range evs {
			agg.Add(e)
		}
	}
	for _, e := range dec.Finish() {
		agg.Add(e)
	}
	got := agg.Response()
	if got.StopReason != ir.StopToolUse {
		t.Fatalf("stop reason = %s, want tool_use", got.StopReason)
	}
	if got.Usage.InputTokens != 50 || got.Usage.CacheReadTokens != 10 ||
		got.Usage.OutputTokens != 30 || got.Usage.ReasoningTokens != 5 {
		t.Fatalf("usage = %+v", got.Usage)
	}
	if got.ServiceTier != "flex" {
		t.Fatalf("tier = %q, want flex", got.ServiceTier)
	}
	var use *ir.ToolUse
	var think *ir.Thinking
	for _, b := range got.Content {
		if b.ToolUse != nil {
			use = b.ToolUse
		}
		if b.Thinking != nil {
			think = b.Thinking
		}
	}
	if use == nil || use.ID != "call_7" || use.Name != "grep" || string(use.Input) != `{"pattern":"TODO"}` || use.Signature != "tsig" {
		t.Fatalf("tool use roundtrip = %+v", use)
	}
	if think == nil || think.Text != "think" || think.Signature != "sig-s" {
		t.Fatalf("thinking roundtrip = %+v", think)
	}
}

func streamNotesOf(t *testing.T, enc codec.StreamEncoder) []string {
	t.Helper()
	sn, ok := enc.(codec.StreamNotes)
	if !ok {
		t.Fatal("encoder missing StreamNotes")
	}
	return sn.Notes()
}

func TestGeminiInboundStreamErrorTerminatesWithoutFinish(t *testing.T) {
	in, _ := codec.Inbound(Name)
	enc := in.NewStreamEncoder(nil)
	if _, err := enc.Encode(ir.Event{Type: ir.EvMessageStart, MessageID: "r1", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	enc.Encode(ir.Event{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockText}})
	enc.Encode(ir.Event{Type: ir.EvTextDelta, Index: 0, Text: "partial"})
	ef, err := enc.Encode(ir.Event{Type: ir.EvError, Err: ir.NewError(ir.ErrTimeout, 0, "", "deadline hit")})
	if err != nil || len(ef) != 1 {
		t.Fatalf("error frames = %d err=%v", len(ef), err)
	}
	later, err := enc.Encode(ir.Event{Type: ir.EvTextDelta, Index: 0, Text: "more"})
	if err != nil || len(later) != 0 || len(enc.Finish()) != 0 {
		t.Fatal("no frames may follow error frame")
	}
	joined := string(ef[0])
	if !strings.Contains(joined, `"error"`) || strings.Contains(joined, "finishReason") {
		t.Fatalf("bad error frame: %s", joined)
	}

	oc, _ := codec.Outbound(Name)
	dec := oc.NewStreamDecoder()
	frame := codec.NewFrameScanner(bytes.NewReader(ef[0]))
	if !frame.Scan() {
		t.Fatal("expected 1 sse frame")
	}
	evs, err := dec.Feed(frame.Frame().Event, frame.Frame().Data)
	if err != nil || len(evs) == 0 || evs[0].Type != ir.EvError || evs[0].Err == nil {
		t.Fatalf("decoded events = %+v err=%v", evs, err)
	}
	if evs[0].Err.Kind != ir.ErrTimeout {
		t.Fatalf("timeout kind lost in stream error: %+v", evs[0].Err)
	}
}

func TestGeminiInboundSDKThinkingSnakeCaseAndUpperSchemaType(t *testing.T) {
	// google-genai Python SDK 实测序列化 thinkingConfig 内层字段为蛇形，
	// Schema.type 为大写枚举；入站必须归一成 IR 小写 Schema 与正确 Thinking。
	body := `{
	  "generationConfig":{
	    "thinkingConfig":{"thinking_budget":2048,"include_thoughts":true},
	    "responseSchema":{"type":"OBJECT","properties":{"name":{"type":"STRING"}}}
	  },
	  "tools":[{"functionDeclarations":[{"name":"grep","parameters":{"type":"OBJECT","properties":{"q":{"type":"STRING"}}}}]}],
	  "contents":[{"role":"user","parts":[{"text":"hi"}]}]
	}`
	req, err := DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if req.Thinking == nil || !req.Thinking.On() || req.Thinking.BudgetTokens != 2048 {
		t.Fatalf("thinking from snake_case budget = %+v", req.Thinking)
	}
	if len(req.Tools) != 1 || !strings.Contains(req.Tools[0].Schema, `"type":"object"`) ||
		!strings.Contains(req.Tools[0].Schema, `"type":"string"`) || strings.Contains(req.Tools[0].Schema, `"OBJECT"`) {
		t.Fatalf("tool schema types not lowercased: %+v", req.Tools)
	}
	if req.ResponseFormat == nil || req.ResponseFormat.Kind != ir.ResponseFormatSchema ||
		!strings.Contains(req.ResponseFormat.Schema, `"type":"object"`) ||
		strings.Contains(req.ResponseFormat.Schema, `"STRING"`) {
		t.Fatalf("response schema = %+v", req.ResponseFormat)
	}
}
