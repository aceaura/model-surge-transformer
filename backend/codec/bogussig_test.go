package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestAnthropicBogusThinkingSignatureStrippedEverywhere(t *testing.T) {
	bogus := []string{
		`{"type":"reasoning","text":"plan"}`,
		`{"type":"reasoning"}`,
		"rs_0abc123",
		"fc_987",
		"call_abcXYZ",
		"msg_0123",
		"ctc_55",
	}
	for _, sig := range bogus {
		th := &ir.Thinking{Text: "plan", Signature: sig, SignatureFrom: codec.ProtocolAnthropic}
		if !codec.ForeignSignature(th, codec.ProtocolAnthropic) {
			t.Errorf("ForeignSignature(%q) = false, want true", sig)
		}
		if _, drop := codec.ForeignEventSignature(sig, codec.ProtocolAnthropic, codec.ProtocolAnthropic); !drop {
			t.Errorf("ForeignEventSignature(%q) not dropped", sig)
		}
		req := &ir.Request{
			Model:    "claude-sonnet-4-5",
			Messages: []ir.Message{{Role: ir.RoleAssistant, Content: []ir.Block{{Type: ir.BlockThinking, Thinking: th}, {Type: ir.BlockText, Text: "ans"}}}},
		}
		body, err := anthropic.EncodeRequest(req)
		if err != nil {
			t.Fatalf("EncodeRequest(%q): %v", sig, err)
		}
		var w struct {
			Messages []struct {
				Content []map[string]any `json:"content"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(body, &w); err != nil {
			t.Fatal(err)
		}
		var gotSig *string
		for _, m := range w.Messages {
			for _, b := range m.Content {
				if b["type"] == "thinking" {
					v := b["signature"].(string)
					gotSig = &v
				}
			}
		}
		if gotSig == nil || *gotSig != "" {
			t.Errorf("wire signature for %q = %v, want empty string key present (body=%s)", sig, gotSig, body)
		}
		// 诊断必须与编码器同口径报出丢弃（不能诊断说没丢、编码器却剥了）。
		notes := codec.DescribeLossy(req, codec.ProtocolAnthropic, codec.Capabilities{Thinking: true, ThinkingSig: true})
		joined := strings.Join(notes, "; ")
		if !strings.Contains(joined, "placeholder JSON or an item/tool id") {
			t.Errorf("DescribeLossy missing bogus signature note for %q: %v", sig, notes)
		}
	}

	// 真签名与短签名、纯前缀无后缀均不误伤。
	for _, sig := range []string{"sig-abc", "EioBClYKQ", "rs_", "fc_", "call_"} {
		th := &ir.Thinking{Text: "plan", Signature: sig, SignatureFrom: codec.ProtocolAnthropic}
		if codec.ForeignSignature(th, codec.ProtocolAnthropic) {
			t.Errorf("ForeignSignature(%q) unexpectedly true", sig)
		}
	}
}
