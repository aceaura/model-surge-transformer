package chatcompletions

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestChatPromptCacheOptionsStripsResponsesOnlySubkeys(t *testing.T) {
	req := &ir.Request{
		Model: "gpt-4.1",
		Messages: []ir.Message{{
			Role:    ir.RoleUser,
			Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}},
		}},
		PromptCacheOptions: json.RawMessage(`{"mode":"explicit","ttl":"30m","prewarm":true,"comparison_response_id":"resp_secret_1"}`),
	}
	for _, enc := range []func(*ir.Request) ([]byte, error){
		EncodeRequest,
		func(r *ir.Request) ([]byte, error) {
			b, _, err := (outboundCodec{}).EncodeRequestLossy(r)
			return b, err
		},
	} {
		body, err := enc(req)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(body), "prewarm") || strings.Contains(string(body), "comparison_response_id") || strings.Contains(string(body), "resp_secret_1") {
			t.Fatalf("Responses-only prompt_cache_options subkeys leaked into chat: %s", body)
		}
		var w struct {
			Opts map[string]any `json:"prompt_cache_options"`
		}
		if err := json.Unmarshal(body, &w); err != nil {
			t.Fatal(err)
		}
		if len(w.Opts) != 2 || w.Opts["mode"] != "explicit" || w.Opts["ttl"] != "30m" {
			t.Fatalf("unexpected prompt_cache_options: %v", w.Opts)
		}
	}

	_, notes, err := (outboundCodec{}).EncodeRequestLossy(req)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(notes, "\n")
	if !strings.Contains(joined, "dropped prompt_cache_options") {
		t.Fatalf("expected loss note for stripped subkeys, got: %v", notes)
	}
	if strings.Contains(joined, "resp_secret_1") {
		t.Fatalf("loss note leaked comparison_response_id value: %s", joined)
	}
}

func TestChatPromptCacheOptionsOnlyExtraKeysOmitsEmptyObject(t *testing.T) {
	req := &ir.Request{
		Model: "gpt-4.1",
		Messages: []ir.Message{{
			Role:    ir.RoleUser,
			Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}},
		}},
		PromptCacheOptions: json.RawMessage(`{"prewarm":true}`),
	}
	body, notes, err := (outboundCodec{}).EncodeRequestLossy(req)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "prompt_cache_options") {
		t.Fatalf("expected prompt_cache_options omitted when only extra keys existed: %s", body)
	}
	if !strings.Contains(strings.Join(notes, "\n"), "dropped prompt_cache_options") {
		t.Fatalf("expected drop note: %v", notes)
	}
}

func TestChatPromptCacheOptionsNativeKeysUntouchedAndSilent(t *testing.T) {
	req := &ir.Request{
		Model: "gpt-4.1",
		Messages: []ir.Message{{
			Role:    ir.RoleUser,
			Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}},
		}},
		PromptCacheOptions: json.RawMessage(`{"mode":"explicit","ttl":"30m"}`),
	}
	body, notes, err := (outboundCodec{}).EncodeRequestLossy(req)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"prompt_cache_options":{"mode":"explicit","ttl":"30m"}`) {
		t.Fatalf("native prompt_cache_options changed: %s", body)
	}
	for _, n := range notes {
		if strings.Contains(n, "prompt_cache_options") {
			t.Fatalf("unexpected prompt_cache_options note for native shape: %s", n)
		}
	}
}
