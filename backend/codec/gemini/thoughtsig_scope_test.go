package gemini_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	"github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestStreamAdjacentSignedThoughtPartsNotConcatenated(t *testing.T) {
	oc, ok := codec.Outbound(gemini.Name)
	if !ok {
		t.Fatal("no gemini outbound")
	}
	dec := oc.NewStreamDecoder()
	frame := `{"candidates":[{"content":{"role":"model","parts":[{"text":"step one","thought":true,"thoughtSignature":"sig-AAA"},{"text":"step two","thought":true,"thoughtSignature":"sig-BBB"},{"functionCall":{"name":"f","args":{"x":1}},"thoughtSignature":"sig-FC"}]}}]}`
	events, err := dec.Feed("", frame)
	if err != nil {
		t.Fatalf("feed: %v", err)
	}
	events = append(events, dec.Finish()...)
	agg := &ir.Aggregator{}
	for _, ev := range events {
		agg.Add(ev)
	}
	resp := agg.Response()
	var th []ir.Thinking
	for _, b := range resp.Content {
		if b.Type == ir.BlockThinking && b.Thinking != nil {
			th = append(th, *b.Thinking)
		}
	}
	if len(th) != 2 {
		t.Fatalf("thinking blocks = %d, want 2: %+v", len(th), resp.Content)
	}
	if th[0].Text != "step one" || th[0].Signature != "sig-AAA" ||
		th[1].Text != "step two" || th[1].Signature != "sig-BBB" {
		t.Fatalf("thinking parts mismatch: %+v", th)
	}

	// 纯签名 part 紧跟未签名思考文本仍合入当前块
	agg2 := &ir.Aggregator{}
	dec3 := oc.NewStreamDecoder()
	ev1, err := dec3.Feed("", `{"candidates":[{"content":{"role":"model","parts":[{"text":"alpha","thought":true}]}}]}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ev1 {
		agg2.Add(e)
	}
	ev2b, err := dec3.Feed("", `{"candidates":[{"content":{"role":"model","parts":[{"thought":true,"thoughtSignature":"sig-ONLY"}]}}]}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ev2b {
		agg2.Add(e)
	}
	for _, e := range dec3.Finish() {
		agg2.Add(e)
	}
	r2 := agg2.Response()
	if len(r2.Content) != 1 || r2.Content[0].Thinking == nil ||
		r2.Content[0].Thinking.Text != "alpha" || r2.Content[0].Thinking.Signature != "sig-ONLY" {
		t.Fatalf("text+trailing sig should merge into one block, got %+v", r2.Content)
	}
}

func TestInboundStreamKeepsThoughtSignatureWithItsText(t *testing.T) {
	in, ok := codec.Inbound(gemini.Name)
	if !ok {
		t.Fatal("no gemini inbound")
	}
	enc := in.NewStreamEncoder(nil)
	events := []ir.Event{
		{Type: ir.EvMessageStart, MessageID: "r1", Model: "gemini-test"},
		{Type: ir.EvBlockStart, Index: 0, Block: &ir.Block{Type: ir.BlockThinking, Thinking: &ir.Thinking{}}},
		{Type: ir.EvThinkingDelta, Index: 0, Text: "why "},
		{Type: ir.EvThinkingDelta, Index: 0, Text: "so"},
		{Type: ir.EvSigDelta, Index: 0, Text: "sig-1", SignatureFrom: gemini.Name},
		{Type: ir.EvBlockStop, Index: 0},
		{Type: ir.EvBlockStart, Index: 1, Block: &ir.Block{Type: ir.BlockThinking, Thinking: &ir.Thinking{}}},
		{Type: ir.EvThinkingDelta, Index: 1, Text: "unsigned thought"},
		{Type: ir.EvBlockStop, Index: 1},
		{Type: ir.EvBlockStart, Index: 2, Block: &ir.Block{Type: ir.BlockThinking, Thinking: &ir.Thinking{Signature: "sig-head", SignatureFrom: gemini.Name}}},
		{Type: ir.EvThinkingDelta, Index: 2, Text: "head text"},
		{Type: ir.EvBlockStop, Index: 2},
		{Type: ir.EvMessageDelta, StopReason: ir.StopEndTurn},
		{Type: ir.EvMessageStop},
	}
	var raw bytes.Buffer
	for _, ev := range events {
		fs, err := enc.Encode(ev)
		if err != nil {
			t.Fatalf("encode: %v", err)
		}
		for _, f := range fs {
			raw.Write(f)
		}
	}
	for _, f := range enc.Finish() {
		raw.Write(f)
	}
	sigParts := 0
	sawPlainThought := false
	for _, line := range strings.Split(raw.String(), "\n") {
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		var w struct {
			Candidates []struct {
				Content *struct {
					Parts []map[string]any `json:"parts"`
				} `json:"content"`
			} `json:"candidates"`
		}
		if err := json.Unmarshal([]byte(data), &w); err != nil {
			t.Fatalf("bad frame %s: %v", data, err)
		}
		for _, c := range w.Candidates {
			if c.Content == nil {
				continue
			}
			for _, p := range c.Content.Parts {
				thought, _ := p["thought"].(bool)
				if !thought {
					continue
				}
				if sig, ok := p["thoughtSignature"].(string); ok && sig != "" {
					sigParts++
					switch sig {
					case "sig-1":
						if p["text"] != "why so" {
							t.Errorf("sig-1 part text = %v, want 'why so' (no detached signature part)", p["text"])
						}
					case "sig-head":
						if p["text"] != "head text" {
							t.Errorf("sig-head part text = %v, want 'head text'", p["text"])
						}
					default:
						t.Errorf("unexpected signature %q in part %v", sig, p)
					}
				} else if txt, _ := p["text"].(string); txt == "unsigned thought" {
					sawPlainThought = true
				} else {
					t.Errorf("unexpected thought part: %v", p)
				}
			}
		}
	}
	if sigParts != 2 {
		t.Errorf("signed thought parts = %d, want 2 (1 per block, sig attached to its text)\nraw:\n%s", sigParts, raw.String())
	}
	if !sawPlainThought {
		t.Errorf("unsigned thought text was not emitted as thought part\nraw:\n%s", raw.String())
	}
}
