package responses

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

const r189BarePDF = "JVBERi0xLjcKJXRlc3QgcGRmIGJvZHkK"

func TestInputFileBareBase64DecodesIntoData(t *testing.T) {
	ic, _ := codec.Inbound("responses")
	ireq, err := ic.DecodeRequest([]byte(`{"model":"gpt-5","input":[{"role":"user","content":[{"type":"input_file","filename":"a.pdf","file_data":"` + r189BarePDF + `"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	var m *ir.Media
	var bt ir.BlockType
	for _, msg := range ireq.Messages {
		for _, b := range msg.Content {
			if b.Media != nil {
				m, bt = b.Media, b.Type
			}
		}
	}
	if m == nil {
		t.Fatal("no media decoded")
	}
	if bt != ir.BlockDocument || m.URL != "" || m.Data == "" {
		t.Fatalf("block type=%v URL=%q Data=%q", bt, m.URL, m.Data)
	}
	raw, err := base64.StdEncoding.DecodeString(m.Data)
	if err != nil || !strings.HasPrefix(string(raw), "%PDF-") {
		t.Errorf("Data not PDF: %q err=%v", raw, err)
	}
}

func TestInputFileBareBase64NativeTargetsAndGuards(t *testing.T) {
	ic, _ := codec.Inbound("responses")
	ireq, _ := ic.DecodeRequest([]byte(`{"model":"gpt-5","input":[{"role":"user","content":[{"type":"input_file","filename":"a.pdf","file_data":"` + r189BarePDF + `"}]}]}`))
	ao, _ := codec.Outbound("anthropic")
	abody, _, err := ao.(codec.LossyEncoder).EncodeRequestLossy(ireq)
	if err != nil {
		t.Fatal(err)
	}
	var am map[string]any
	json.Unmarshal(abody, &am)
	found := false
	for _, msg := range am["messages"].([]any) {
		for _, br := range msg.(map[string]any)["content"].([]any) {
			bm := br.(map[string]any)
			if bm["type"] == "document" {
				src := bm["source"].(map[string]any)
				if src["type"] == "base64" && src["media_type"] == "application/pdf" {
					found = true
				}
			}
		}
	}
	if !found {
		t.Errorf("anthropic not base64 doc: %s", abody)
	}

	// Guards: URL file_data, data URI, non-base64 fallback unchanged.
	for _, tc := range []struct{ in, wantURL, wantDataSub string }{
		{"https://example.com/a.pdf", "https://example.com/a.pdf", ""},
		{"data:application/pdf;base64," + r189BarePDF, "", r189BarePDF},
		{"not a url or base64 !!!", "not a url or base64 !!!", ""},
	} {
		r2, err := ic.DecodeRequest([]byte(`{"model":"gpt-5","input":[{"role":"user","content":[{"type":"input_file","filename":"a.pdf","file_data":"` + tc.in + `"}]}]}`))
		if err != nil {
			t.Fatal(err)
		}
		var got *ir.Media
		for _, msg := range r2.Messages {
			for _, b := range msg.Content {
				if b.Media != nil {
					got = b.Media
				}
			}
		}
		if got == nil || got.URL != tc.wantURL || (tc.wantDataSub != "" && got.Data != tc.wantDataSub) {
			t.Errorf("guard failed for %q: %+v", tc.in, got)
		}
	}
}
