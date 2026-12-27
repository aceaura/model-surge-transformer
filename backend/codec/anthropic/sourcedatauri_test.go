package anthropic

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r187DecodeMedia(t *testing.T, contentPart string) (ir.Block, *ir.Request) {
	t.Helper()
	ic, ok := codec.Inbound("anthropic")
	if !ok {
		t.Fatal("anthropic inbound missing")
	}
	ireq, err := ic.DecodeRequest([]byte(`{"model":"claude-sonnet-4-5","max_tokens":64,"messages":[{"role":"user","content":[` + contentPart + `]}]}`))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	for _, m := range ireq.Messages {
		for _, b := range m.Content {
			if b.Media != nil {
				return b, ireq
			}
		}
	}
	t.Fatal("no media block")
	return ir.Block{}, nil
}

func TestAnthropicURLSourceDataURIUnwrappedToBase64(t *testing.T) {
	b, ireq := r187DecodeMedia(t, `{"type":"image","source":{"type":"url","url":"data:image/png;base64,iVBORw0KGgowMTIzNDU2Nzg5YWJjZGVm"}}`)
	if b.Type != ir.BlockImage {
		t.Errorf("block type=%q want image", b.Type)
	}
	if b.Media.URL != "" {
		t.Errorf("URL should be cleared, got %q", b.Media.URL)
	}
	if b.Media.MediaType != "image/png" {
		t.Errorf("MediaType=%q want image/png", b.Media.MediaType)
	}
	raw, err := base64.StdEncoding.DecodeString(b.Media.Data)
	if err != nil || !strings.HasPrefix(string(raw), "\x89PNG\r\n\x1a\n") {
		t.Errorf("Data did not decode to PNG bytes: raw=%q err=%v", raw, err)
	}

	ao, _ := codec.Outbound("anthropic")
	abody, _, err := ao.(codec.LossyEncoder).EncodeRequestLossy(ireq)
	if err != nil {
		t.Fatal(err)
	}
	var am map[string]any
	json.Unmarshal(abody, &am)
	src := am["messages"].([]any)[0].(map[string]any)["content"].([]any)[0].(map[string]any)["source"].(map[string]any)
	if src["type"] != "base64" || src["media_type"] != "image/png" || src["data"] != b.Media.Data {
		t.Errorf("anthropic re-encode source wrong: %v", src)
	}

	co, _ := codec.Outbound("chat_completions")
	cbody, _, err := co.(codec.LossyEncoder).EncodeRequestLossy(ireq)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(cbody), "base64,data:") || strings.Count(string(cbody), "data:image/png;base64,") != 1 {
		t.Errorf("chat double data URI prefix: %s", cbody)
	}
}

func TestAnthropicBase64SourceStripsEmbeddedDataURI(t *testing.T) {
	_, ireq := r187DecodeMedia(t, `{"type":"image","source":{"type":"base64","media_type":"image/png","data":"data:image/png;base64,iVBORw0KGgowMTIzNDU2Nzg5YWJjZGVm"}}`)
	for _, target := range []string{"anthropic", "chat_completions", "responses", "gemini"} {
		oc, ok := codec.Outbound(target)
		if !ok {
			t.Fatalf("outbound %s missing", target)
		}
		body, notes, err := oc.(codec.LossyEncoder).EncodeRequestLossy(ireq)
		if err != nil {
			t.Fatalf("%s encode: %v", target, err)
		}
		if strings.Contains(string(body), "base64,data:") {
			t.Errorf("%s body has double data: prefix: %s", target, body)
		}
		for _, n := range notes {
			if strings.Contains(n, "dropped") && strings.Contains(n, "image") {
				t.Errorf("%s unexpected image loss note: %s", target, n)
			}
		}
	}
}

func TestAnthropicFoldedBase64CanonicalizedOnDecode(t *testing.T) {
	b, _ := r187DecodeMedia(t, `{"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORw0KGg\r\nwMTIzNDU2Nzg5YWJjZGVm"}}`)
	if strings.ContainsAny(b.Media.Data, " \r\n\t") {
		t.Errorf("whitespace left in base64 Data: %q", b.Media.Data)
	}
	if _, err := base64.StdEncoding.DecodeString(b.Media.Data); err != nil {
		t.Errorf("Data not valid padded std base64: %q err=%v", b.Media.Data, err)
	}
	b2, _ := r187DecodeMedia(t, `{"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORw0KGgwMTIzNDU2Nzg5YWJjZGVm"}}`)
	if b.Media.Data != b2.Media.Data {
		t.Errorf("padded/folded variants differ: %q vs %q", b.Media.Data, b2.Media.Data)
	}
}

func TestAnthropicDataURINormalizationLeavesTextSourceAndPlainURLAlone(t *testing.T) {
	b1, _ := r187DecodeMedia(t, `{"type":"document","source":{"type":"text","media_type":"text/plain","data":"data:text/plain,hello"}}`)
	if b1.Media == nil {
		t.Fatal("no media for text document")
	}
	raw, err := base64.StdEncoding.DecodeString(b1.Media.Data)
	if err != nil || string(raw) != "data:text/plain,hello" {
		t.Errorf("R127 plain text source altered: raw=%q err=%v", raw, err)
	}

	b2, _ := r187DecodeMedia(t, `{"type":"image","source":{"type":"url","url":"https://example.com/a.png"}}`)
	if b2.Media.URL != "https://example.com/a.png" || b2.Media.Data != "" {
		t.Errorf("plain URL changed: %+v", b2.Media)
	}

	b3, _ := r187DecodeMedia(t, `{"type":"document","source":{"type":"url","url":"data:text/plain,hello"}}`)
	if b3.Media.URL != "data:text/plain,hello" || b3.Media.Data != "" {
		t.Errorf("non-base64 data URI should not be split: %+v", b3.Media)
	}
}
