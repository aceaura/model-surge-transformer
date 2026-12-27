package codec_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestGeminiNativeThinkingLevelLossyNotesMatchEncoder(t *testing.T) {
	gemCaps := codec.Capabilities{Thinking: true}
	// Gemini 3 native level: no synthesized budget note.
	req := &ir.Request{
		Model: "gemini-3-pro-preview", MaxTokens: 8192,
		Thinking: &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Effort: "low"},
	}
	notes := codec.DescribeLossy(req.Clone(), codec.ProtocolGemini, gemCaps)
	for _, n := range notes {
		if strings.Contains(n, "filled in thinking budget") {
			t.Fatalf("native thinkingLevel must not report synthesized budget: %v", notes)
		}
	}

	// xhigh → high downmap is reported as info-level rewrote, not loss or filled budget.
	reqX := &ir.Request{
		Model: "gemini-3-pro-preview", MaxTokens: 8192,
		Thinking: &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Effort: "xhigh"},
	}
	notesX := codec.DescribeLossy(reqX.Clone(), codec.ProtocolGemini, gemCaps)
	diags := codec.DiagnosticsFromNotes(notesX, "chat_completions", codec.ProtocolGemini, codec.StageEncodeRequest)
	if codec.HasLoss(diags) {
		t.Fatalf("xhigh→high fold must be info, not loss: %+v", diags)
	}
	joined := strings.Join(notesX, "; ")
	if !strings.Contains(joined, "rewrote thinking effort") || strings.Contains(joined, "filled in thinking budget") {
		t.Fatalf("expected rewrote thinking effort note only, got %v", notesX)
	}

	// Gemini 2.5 keeps legacy filled budget synthesis note.
	req25 := &ir.Request{
		Model: "gemini-2.5-pro", MaxTokens: 8192,
		Thinking: &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Effort: "low"},
	}
	notes25 := codec.DescribeLossy(req25.Clone(), codec.ProtocolGemini, gemCaps)
	if !strings.Contains(strings.Join(notes25, "; "), "filled in thinking budget") {
		t.Fatalf("gemini 2.5 must keep filled budget note, got %v", notes25)
	}
}
