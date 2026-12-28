package codec_test

import (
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

func r272uaGeminiNSBody() []byte {
	return []byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"Rain totals rose 18% across the valley this month."}]},"citationMetadata":{"citationSources":[{"uri":"https://wx.example.com/rain-report","title":"Rain Report Daily","license":"CC-BY-4.0"},{"uri":"https://climate.example.org/weekly","title":"Climate Weekly"}]},"finishReason":"STOP","index":0}],"modelVersion":"gemini-2.5-flash"}`)
}

func r272uaGeminiSTFrames() []string {
	return []string{
		"event: message\ndata: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"Rain totals rose 18% \"}]} ,\"index\":0}]}\n\n",
		"event: message\ndata: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"across the valley.\"}]},\"citationMetadata\":{\"citationSources\":[{\"uri\":\"https://wx.example.com/rain-report\",\"title\":\"Rain Report Daily\"},{\"uri\":\"https://climate.example.org/weekly\",\"title\":\"Climate Weekly\"}]},\"finishReason\":\"STOP\",\"index\":0}]}\n\n",
	}
}

func r272uaCitationTitles(cits []ir.Citation) map[string]string {
	out := map[string]string{}
	for _, c := range cits {
		out[c.URL] = c.Title
	}
	return out
}

func TestR272UAGeminiCitationSourceTitleNonStream(t *testing.T) {
	oc, _ := codec.Outbound("gemini")
	resp, err := oc.DecodeResponse(r272uaGeminiNSBody())
	if err != nil {
		t.Fatalf("decode gemini non-stream: %v", err)
	}
	var got []ir.Citation
	for _, b := range resp.Content {
		got = append(got, b.Citations...)
	}
	titles := r272uaCitationTitles(got)
	if titles["https://wx.example.com/rain-report"] != "Rain Report Daily" ||
		titles["https://climate.example.org/weekly"] != "Climate Weekly" {
		t.Fatalf("gemini citationSources titles lost on decode: got %#v", titles)
	}

	ic, _ := codec.Inbound("gemini")
	body, err := ic.EncodeResponse(resp)
	if err != nil {
		t.Fatalf("encode gemini non-stream: %v", err)
	}
	var wire struct {
		Candidates []struct {
			CitationMetadata struct {
				CitationSources []struct {
					URI   string `json:"uri"`
					Title string `json:"title"`
				} `json:"citationSources"`
			} `json:"citationMetadata"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		t.Fatalf("unmarshal gemini re-encoded: %v", err)
	}
	if len(wire.Candidates) != 1 || len(wire.Candidates[0].CitationMetadata.CitationSources) != 2 {
		t.Fatalf("expected 2 citationSources, got %s", string(body))
	}
	encTitles := map[string]string{}
	for _, s := range wire.Candidates[0].CitationMetadata.CitationSources {
		encTitles[s.URI] = s.Title
	}
	if encTitles["https://wx.example.com/rain-report"] != "Rain Report Daily" ||
		encTitles["https://climate.example.org/weekly"] != "Climate Weekly" {
		t.Fatalf("gemini re-encoded citationSources titles wrong: %#v (wire %s)", encTitles, string(body))
	}

	// 跨族正向路径：Chat url_citation.title 编码到 Gemini 也必须带上 title。
	chatNS := []byte(`{"id":"chatcmpl-Wx9kLm2p","object":"chat.completion","created":1735000000,"model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"Valley rainfall rose.","annotations":[{"type":"url_citation","url_citation":{"url":"https://news.example.com/storm","title":"Storm Bulletin","start_index":0,"end_index":5}}]},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":6,"total_tokens":11}}`)
	coc, _ := codec.Outbound("chat_completions")
	cresp, err := coc.DecodeResponse(chatNS)
	if err != nil {
		t.Fatalf("chat decode: %v", err)
	}
	gbody, err := ic.EncodeResponse(cresp)
	if err != nil {
		t.Fatalf("gemini encode from chat: %v", err)
	}
	if !strings.Contains(string(gbody), `"title":"Storm Bulletin"`) {
		t.Fatalf("cross-family chat->gemini lost citation title: %s", string(gbody))
	}
}

func TestR272UAGeminiCitationSourceTitleStream(t *testing.T) {
	oc, _ := codec.Outbound("gemini")
	dec := oc.NewStreamDecoder()
	ic, _ := codec.Inbound("gemini")
	enc := ic.NewStreamEncoder(&ir.Request{Model: "gemini-2.5-flash", Stream: true})

	var outSSE strings.Builder
	for _, raw := range r272uaGeminiSTFrames() {
		parts := strings.SplitN(strings.TrimPrefix(raw, "event: "), "\ndata: ", 2)
		evs, err := dec.Feed(parts[0], parts[1])
		if err != nil {
			t.Fatalf("decode stream feed: %v", err)
		}
		for _, ev := range evs {
			bs, err := enc.Encode(ev)
			if err != nil {
				t.Fatalf("encode stream ev: %v", err)
			}
			for _, b := range bs {
				outSSE.Write(b)
				outSSE.WriteByte('\n')
			}
		}
	}
	tail := dec.Finish()
	for _, ev := range tail {
		bs, err := enc.Encode(ev)
		if err != nil {
			t.Fatalf("encode tail ev: %v", err)
		}
		for _, b := range bs {
			outSSE.Write(b)
			outSSE.WriteByte('\n')
		}
	}
	for _, fr := range enc.Finish() {
		outSSE.Write(fr)
		outSSE.WriteByte('\n')
	}

	dec2 := oc.NewStreamDecoder()
	sc := codec.NewFrameScanner(strings.NewReader(outSSE.String()))
	titles := map[string]string{}
	sawCitationFrame := false
	for sc.Scan() {
		f := sc.Frame()
		evs, err := dec2.Feed(f.Event, f.Data)
		if err != nil {
			t.Fatalf("re-decode gemini stream: %v", err)
		}
		for _, ev := range evs {
			if ev.Type == ir.EvCitation {
				sawCitationFrame = true
				for k, v := range r272uaCitationTitles(ev.Citations) {
					titles[k] = v
				}
			}
		}
	}
	if !sawCitationFrame || titles["https://wx.example.com/rain-report"] != "Rain Report Daily" ||
		titles["https://climate.example.org/weekly"] != "Climate Weekly" {
		t.Fatalf("stream roundtrip lost citationSource titles: saw=%v titles=%#v sse=%s", sawCitationFrame, titles, outSSE.String())
	}
}

func TestR272UACitationRangeAndURLContractControl(t *testing.T) {
	// Gemini citationSources 本身不带字符范围，HasRange() 契约保持 false（锁定行为）。
	goc, _ := codec.Outbound("gemini")
	gresp, err := goc.DecodeResponse(r272uaGeminiNSBody())
	if err != nil {
		t.Fatalf("gemini decode: %v", err)
	}
	count := 0
	for _, b := range gresp.Content {
		for _, c := range b.Citations {
			count++
			if c.HasRange() {
				t.Fatalf("citationSource without indices must not report HasRange: %+v", c)
			}
			if c.URL == "" {
				t.Fatalf("citation missing URL: %+v", c)
			}
		}
	}
	if count != 2 {
		t.Fatalf("expected 2 decoded citations, got %d", count)
	}
}
