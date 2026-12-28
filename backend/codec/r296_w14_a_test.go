package codec_test

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r296vaEncodeLossy(t *testing.T, outProto string, req *ir.Request) map[string]any {
	t.Helper()
	oc, ok := codec.Outbound(outProto)
	if !ok {
		t.Fatalf("outbound %s missing", outProto)
	}
	le, ok := oc.(codec.LossyEncoder)
	if !ok {
		t.Fatalf("outbound %s is not a LossyEncoder", outProto)
	}
	body, _, err := le.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy %s: %v", outProto, err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("unmarshal %s wire: %v", outProto, err)
	}
	return m
}

func r296vaIsCanonicalStdB64(s string) bool {
	if s == "" || strings.ContainsAny(s, " \t\r\n-_") {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(s)
	return err == nil && base64.StdEncoding.EncodeToString(raw) == s
}

func r296vaChatMediaBlocks(t *testing.T, parts []any) []*ir.Media {
	t.Helper()
	msg, err := json.Marshal(map[string]any{"role": "user", "content": parts})
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(map[string]any{"model": "gpt-4o", "messages": []json.RawMessage{msg}})
	if err != nil {
		t.Fatal(err)
	}
	ic, ok := codec.Inbound(codec.ProtocolChatCompletions)
	if !ok {
		t.Fatal("chat inbound missing")
	}
	req, err := ic.DecodeRequest(body)
	if err != nil {
		t.Fatalf("DecodeRequest chat: %v", err)
	}
	out := []*ir.Media{}
	for _, b := range req.Messages[0].Content {
		if b.Media != nil {
			out = append(out, b.Media)
		}
	}
	return out
}

func TestR296VAChatInlineBase64NormalizedForCrossFamily(t *testing.T) {
	rawPNG1 := []byte("iVBORw0KGgo\r\nTEST-PAYLOAD-ONE-0123456789")
	std1 := base64.StdEncoding.EncodeToString(rawPNG1)
	folded1 := std1[:12] + "\r\n" + std1[12:24] + "\n  " + std1[24:]

	rawPNG2 := []byte{0xfb, 0xff, 0xef, 0x01, 0x02, 0xf0, 0x9f}
	urlB64 := base64.RawURLEncoding.EncodeToString(rawPNG2) // URL-safe, unpadded, has '-' / '_'
	if !strings.ContainsAny(urlB64, "-_") {
		t.Fatalf("fixture url-safe base64 lacks -/_: %s", urlB64)
	}
	wantPNG2 := base64.StdEncoding.EncodeToString(rawPNG2)

	rawAudio := []byte{0x52, 0x49, 0x46, 0x46, 0xfb, 0xff, 0xef, 0x99, 0x88, 0x77}
	stdAudio := base64.StdEncoding.EncodeToString(rawAudio)
	foldedAudio := stdAudio[:6] + " \n" + stdAudio[6:]
	wantAudio := base64.StdEncoding.EncodeToString(rawAudio)

	rawPDF := []byte("%PDF-1.7\nbinary-pdf-content-for-r296va")
	stdPDF := base64.StdEncoding.EncodeToString(rawPDF)
	foldedPDF := stdPDF[:10] + "\n" + stdPDF[10:]
	wantPDF := base64.StdEncoding.EncodeToString(rawPDF)

	medias := r296vaChatMediaBlocks(t, []any{
		map[string]any{"type": "image_url", "image_url": map[string]any{
			"url": "data:image/png;base64," + folded1, "detail": "high",
		}},
		map[string]any{"type": "image_url", "image_url": map[string]any{
			"url": "data:image/png;base64," + urlB64,
		}},
		map[string]any{"type": "input_audio", "input_audio": map[string]any{
			"data": foldedAudio, "format": "wav",
		}},
		map[string]any{"type": "file", "file": map[string]any{
			"filename": "doc.pdf", "file_data": "data:application/pdf;base64," + foldedPDF,
		}},
	})
	if len(medias) != 4 {
		t.Fatalf("expected 4 media blocks, got %d", len(medias))
	}
	wantDatas := []string{std1, wantPNG2, wantAudio, wantPDF}
	for i, m := range medias {
		if m.Data != wantDatas[i] {
			t.Errorf("media[%d].Data = %q, want canonical std base64 %q", i, m.Data, wantDatas[i])
		}
	}
	if medias[0].Detail != "high" || medias[0].MediaType != "image/png" || medias[2].MediaType != "audio/wav" {
		t.Errorf("media metadata changed unexpectedly: %+v", medias)
	}

	// Rebuild full request for cross-family encoding via public Inbound/Outbound.
	parts := []any{
		map[string]any{"type": "image_url", "image_url": map[string]any{
			"url": "data:image/png;base64," + folded1, "detail": "high",
		}},
		map[string]any{"type": "image_url", "image_url": map[string]any{
			"url": "data:image/png;base64," + urlB64,
		}},
		map[string]any{"type": "input_audio", "input_audio": map[string]any{
			"data": foldedAudio, "format": "wav",
		}},
		map[string]any{"type": "file", "file": map[string]any{
			"filename": "doc.pdf", "file_data": "data:application/pdf;base64," + foldedPDF,
		}},
	}
	body, _ := json.Marshal(map[string]any{"model": "gpt-4o", "messages": []any{map[string]any{"role": "user", "content": parts}}})
	ic, _ := codec.Inbound(codec.ProtocolChatCompletions)
	req, err := ic.DecodeRequest(body)
	if err != nil {
		t.Fatal(err)
	}

	gem := r296vaEncodeLossy(t, codec.ProtocolGemini, req)
	gemB64 := map[string]bool{}
	for _, c := range gem["contents"].([]any) {
		for _, p := range c.(map[string]any)["parts"].([]any) {
			pm := p.(map[string]any)
			if inl, ok := pm["inlineData"].(map[string]any); ok {
				ds := inl["data"].(string)
				if !r296vaIsCanonicalStdB64(ds) {
					t.Errorf("gemini inlineData.data is not canonical std base64: %q", ds)
				}
				gemB64[ds] = true
			}
		}
	}
	for _, w := range []string{std1, wantPNG2, wantAudio, wantPDF} {
		if !gemB64[w] {
			t.Errorf("gemini inlineData missing canonical base64 %q", w)
		}
	}

	anth := r296vaEncodeLossy(t, codec.ProtocolAnthropic, req)
	anthB64 := map[string]bool{}
	for _, c := range anth["messages"].([]any) {
		for _, blk := range c.(map[string]any)["content"].([]any) {
			bm := blk.(map[string]any)
			if src, ok := bm["source"].(map[string]any); ok && src["type"] == "base64" {
				ds := src["data"].(string)
				if !r296vaIsCanonicalStdB64(ds) {
					t.Errorf("anthropic source.data is not canonical std base64: %q", ds)
				}
				anthB64[ds] = true
			}
		}
	}
	for _, w := range []string{std1, wantPNG2, wantPDF} {
		if !anthB64[w] {
			t.Errorf("anthropic source.data missing canonical base64 %q", w)
		}
	}
}

func TestR296VAPositiveCanonicalBase64AndRemoteURLUnchanged(t *testing.T) {
	pngCanonical := "iVBORw0KGgo="
	audioCanonical := base64.StdEncoding.EncodeToString([]byte("RIFF1234WAVE"))
	medias := r296vaChatMediaBlocks(t, []any{
		map[string]any{"type": "image_url", "image_url": map[string]any{
			"url": "data:image/png;base64," + pngCanonical, "detail": "low",
		}},
		map[string]any{"type": "image_url", "image_url": map[string]any{
			"url": "https://example.com/pic.png",
		}},
		map[string]any{"type": "input_audio", "input_audio": map[string]any{
			"data": audioCanonical, "format": "mp3",
		}},
	})
	if len(medias) != 3 {
		t.Fatalf("expected 3 media blocks, got %d", len(medias))
	}
	if medias[0].Data != pngCanonical || medias[0].Detail != "low" || medias[0].MediaType != "image/png" {
		t.Errorf("canonical image changed: %+v", medias[0])
	}
	if medias[1].URL != "https://example.com/pic.png" || medias[1].Data != "" {
		t.Errorf("remote URL image changed: %+v", medias[1])
	}
	if medias[2].Data != audioCanonical {
		t.Errorf("canonical audio changed: %q", medias[2].Data)
	}
}
