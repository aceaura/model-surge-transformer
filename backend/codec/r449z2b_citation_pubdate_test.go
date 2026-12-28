package codec_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
)

// citationMetadata.citationSources[].publicationDate 是官方 CitationSource 的
// Output-only 字段（来源的出版日期，GoogleTypeDate {year,month,day}），与 license
// 同维：ir.Citation 没有承载出版日期的槽位（URL/Title/CitedText/Start/End/
// EncryptedIndex/WireType/Raw 都不是它）。license 的丢弃已经计数注记，而
// publicationDate 在 wireCitationSource 里根本没有建模，json.Unmarshal 静默吞掉，
// 流式与非流式两条路径都不报——客户端无从知道引用来源的出版日期被抹掉了。
// 本测试锁定：真载荷（含 year-only 部分日期）必须经注记报出；缺席与空壳 {}
// 不算载荷、不报；只有 license 没有 publicationDate 时只报 license、不误报出版日期。

const r449z2bPubDateMarker = "publication date"

// 造一份带单个引用来源的 gemini 非流式响应。pubDate 为
// publicationDate 的 JSON 值；空串表示整个键缺席。
func r449z2bNSBody(pubDate string) []byte {
	src := `{"uri":"https://news.example.com/story","title":"Story","startIndex":0,"endIndex":12,"license":"CC-BY"`
	if pubDate != "" {
		src += `,"publicationDate":` + pubDate
	}
	src += `}`
	return []byte(`{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Cited statement here."}]},"finishReason":"STOP","citationMetadata":{"citationSources":[` + src + `]}}],"modelVersion":"gemini-2.5-flash","responseId":"resp_Wx9kLm2pQ7"}`)
}

func r449z2bNotesContain(notes []string, marker string) bool {
	for _, n := range notes {
		if strings.Contains(n, marker) {
			return true
		}
	}
	return false
}

func r449z2bNonStreamNotes(t *testing.T, body []byte) []string {
	t.Helper()
	oc, ok := codec.Outbound(codec.ProtocolGemini)
	if !ok {
		t.Fatal("gemini outbound missing")
	}
	ld, ok := oc.(codec.LossyResponseDecoder)
	if !ok {
		t.Fatal("gemini does not implement LossyResponseDecoder")
	}
	resp, notes, err := ld.DecodeResponseLossy(body)
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	// 来源身份（URL）必须照常存活，出版日期注记不得以牺牲引用为代价。
	var urls []string
	for _, b := range resp.Content {
		for _, c := range b.Citations {
			urls = append(urls, c.URL)
		}
	}
	found := false
	for _, u := range urls {
		if u == "https://news.example.com/story" {
			found = true
		}
	}
	if !found {
		t.Errorf("citation URL lost while probing publicationDate: %v", urls)
	}
	return notes
}

func r449z2bStreamNotes(t *testing.T, pubDate string) []string {
	t.Helper()
	oc, ok := codec.Outbound(codec.ProtocolGemini)
	if !ok {
		t.Fatal("gemini outbound missing")
	}
	dec := oc.NewStreamDecoder()
	src := `{"uri":"https://news.example.com/story","title":"Story","license":"CC-BY"`
	if pubDate != "" {
		src += `,"publicationDate":` + pubDate
	}
	src += `}`
	frame := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Cited statement here."}]},"finishReason":"STOP","citationMetadata":{"citationSources":[` + src + `]}}],"modelVersion":"gemini-2.5-flash","responseId":"resp_Wx9kLm2pQ7"}`
	if _, err := dec.Feed("message", frame); err != nil {
		t.Fatalf("stream Feed: %v", err)
	}
	dec.Finish()
	sn, ok := dec.(interface{ Notes() []string })
	if !ok {
		t.Fatal("gemini stream decoder has no Notes()")
	}
	return sn.Notes()
}

// 非流式：真载荷（完整日期与 year-only 部分日期）都必须报出出版日期丢弃。
func TestR449Z2BNonStreamPublicationDateNote(t *testing.T) {
	for _, pd := range []string{`{"year":2024,"month":5,"day":15}`, `{"year":2023}`} {
		notes := r449z2bNonStreamNotes(t, r449z2bNSBody(pd))
		if !r449z2bNotesContain(notes, r449z2bPubDateMarker) {
			t.Errorf("publicationDate=%s 被静默丢弃，未报出版日期注记：%v", pd, notes)
		}
	}
}

// 流式：与非流式同损同报，真载荷必须经 Notes() 报出。
func TestR449Z2BStreamPublicationDateNote(t *testing.T) {
	notes := r449z2bStreamNotes(t, `{"year":2024,"month":5,"day":15}`)
	if !r449z2bNotesContain(notes, r449z2bPubDateMarker) {
		t.Errorf("流式 publicationDate 被静默丢弃，未报出版日期注记：%v", notes)
	}
}

// 控制组：缺席、空壳 {}、只有 license 三种情形都不得报出版日期注记。
// 只有 license 时 license 注记照常在场（同维字段各自分账，不互相顶替）。
func TestR449Z2BPublicationDateControls(t *testing.T) {
	for _, pd := range []string{"", `{}`} {
		notes := r449z2bNonStreamNotes(t, r449z2bNSBody(pd))
		if r449z2bNotesContain(notes, r449z2bPubDateMarker) {
			t.Errorf("publicationDate=%q 不该报出版日期注记：%v", pd, notes)
		}
		snotes := r449z2bStreamNotes(t, pd)
		if r449z2bNotesContain(snotes, r449z2bPubDateMarker) {
			t.Errorf("流式 publicationDate=%q 不该报出版日期注记：%v", pd, snotes)
		}
	}
	// license-only（publicationDate 缺席）：license 注记在场、出版日期注记缺席。
	notes := r449z2bNonStreamNotes(t, r449z2bNSBody(""))
	if !r449z2bNotesContain(notes, "license") {
		t.Errorf("license 在场却未报 license 注记：%v", notes)
	}
	if r449z2bNotesContain(notes, r449z2bPubDateMarker) {
		t.Errorf("无 publicationDate 却误报出版日期注记：%v", notes)
	}
}
