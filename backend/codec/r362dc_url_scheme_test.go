// Placement: backend/codec/r362dc_url_scheme_test.go
// Package: codec_test（外部测试包，放 backend/codec/ 目录）
//
// R362DC（W36 车道 C）：不可拉取 scheme 的 URL-only 媒体跨族静默直传。
//
// anthropic 出站对非 http(s) 的 URL-only 媒体已有降级+注记（r275wb 锁定），
// 但 chat image_url / responses input_image / gemini fileData 三个槽位把
// gs://（gemini 原生）、ftp://、file:// 等上游拉取器取不到的 scheme 原样
// 直传：上游按 invalid_image_url / unsupported file uri 拒整轮，且零注记。
// 带内联字节时同理：私有 scheme URL 优先于 base64 被写出去，字节明明在手
// 却递了一个必败的引用。本组测试锁定修复后的处置：
//   - URL-only 且 scheme 不可拉取 → 降级为说明性文本占位 + 恰一条有损注记；
//   - 有内联字节 → 回落 data URI / inlineData，私有 URL 不再出现；
//   - http(s)/data:（OpenAI 系）与 http(s)/gs://（gemini）照常直传、零注记。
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

func r362dcDecode(t *testing.T, in, body string) *ir.Request {
	t.Helper()
	ic, ok := codec.Inbound(in)
	if !ok {
		t.Fatalf("inbound %q not registered", in)
	}
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("decode %s request: %v", in, err)
	}
	return req
}

func r362dcEncode(t *testing.T, out string, req *ir.Request) ([]byte, []string) {
	t.Helper()
	oc, ok := codec.Outbound(out)
	if !ok {
		t.Fatalf("outbound %q not registered", out)
	}
	le, ok := oc.(codec.LossyEncoder)
	if !ok {
		t.Fatalf("outbound %q must implement LossyEncoder", out)
	}
	body, notes, err := le.EncodeRequestLossy(req.Clone())
	if err != nil {
		t.Fatalf("%s EncodeRequestLossy: %v", out, err)
	}
	plain, err := oc.EncodeRequest(req.Clone())
	if err != nil {
		t.Fatalf("%s EncodeRequest: %v", out, err)
	}
	if string(body) != string(plain) {
		t.Fatalf("%s: lossy 与 plain 请求体不一致", out)
	}
	return body, notes
}

// r362dcChatImageURLs 取 chat 请求体里全部 image_url.url。
func r362dcChatImageURLs(t *testing.T, body []byte) []string {
	t.Helper()
	var wire struct {
		Messages []struct {
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		t.Fatalf("unmarshal chat body: %v", err)
	}
	var urls []string
	for _, m := range wire.Messages {
		var parts []struct {
			Type     string `json:"type"`
			ImageURL *struct {
				URL string `json:"url"`
			} `json:"image_url"`
		}
		if json.Unmarshal(m.Content, &parts) != nil {
			continue // 裸字符串 content
		}
		for _, p := range parts {
			if p.Type == "image_url" && p.ImageURL != nil {
				urls = append(urls, p.ImageURL.URL)
			}
		}
	}
	return urls
}

// r362dcResponsesImageURLs 取 responses 请求体里全部 input_image.image_url。
func r362dcResponsesImageURLs(t *testing.T, body []byte) []string {
	t.Helper()
	var wire struct {
		Input []struct {
			Content []struct {
				Type     string `json:"type"`
				ImageURL string `json:"image_url"`
			} `json:"content"`
		} `json:"input"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		t.Fatalf("unmarshal responses body: %v", err)
	}
	var urls []string
	for _, item := range wire.Input {
		for _, p := range item.Content {
			if p.Type == "input_image" {
				urls = append(urls, p.ImageURL)
			}
		}
	}
	return urls
}

// r362dcGeminiFileURIs 取 gemini 请求体里全部 fileData.fileUri。
func r362dcGeminiFileURIs(t *testing.T, body []byte) []string {
	t.Helper()
	var wire struct {
		Contents []struct {
			Parts []struct {
				FileData *struct {
					FileURI string `json:"fileUri"`
				} `json:"fileData"`
			} `json:"parts"`
		} `json:"contents"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		t.Fatalf("unmarshal gemini body: %v", err)
	}
	var urls []string
	for _, c := range wire.Contents {
		for _, p := range c.Parts {
			if p.FileData != nil {
				urls = append(urls, p.FileData.FileURI)
			}
		}
	}
	return urls
}

// r362dcPrivateScheme 报告 URL 是否为上游拉取器取不到的私有 scheme。
func r362dcPrivateScheme(u string) bool {
	return !(strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") ||
		strings.HasPrefix(u, "data:") || strings.HasPrefix(u, "gs://"))
}

// r362dcRequireDowngradeNote 断言恰有一条「URL-only 不可拉取 → 降级文本」注记。
func r362dcRequireDowngradeNote(t *testing.T, notes []string, kind string) {
	t.Helper()
	var hits []string
	for _, n := range notes {
		if strings.Contains(n, kind+" blocks") && strings.Contains(n, "downgraded to a text placeholder") {
			hits = append(hits, n)
		}
	}
	if len(hits) != 1 {
		t.Fatalf("expected exactly one %s blocks downgrade note, got notes=%v", kind, notes)
	}
}

const r362dcGeminiGCSImageBody = `{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"please inspect the attachment"},{"fileData":{"mimeType":"image/png","fileUri":"gs://my-bucket/photos/cat.png"}}]}]}`

// TestR362DCGeminiGCSImageToOpenAIFamily：gemini 原生 gs:// URL-only 图片投给
// OpenAI 系两族不得直传私有 scheme（上游拉取器只认 http(s)/data:），应降级为
// 携带原引用的文本占位并恰报一条注记。
func TestR362DCGeminiGCSImageToOpenAIFamily(t *testing.T) {
	req := r362dcDecode(t, codec.ProtocolGemini, r362dcGeminiGCSImageBody)
	for _, out := range []string{codec.ProtocolChatCompletions, codec.ProtocolResponses} {
		t.Run(out, func(t *testing.T) {
			body, notes := r362dcEncode(t, out, req)
			var urls []string
			if out == codec.ProtocolChatCompletions {
				urls = r362dcChatImageURLs(t, body)
			} else {
				urls = r362dcResponsesImageURLs(t, body)
			}
			for _, u := range urls {
				if strings.HasPrefix(u, "gs://") {
					t.Errorf("%s emitted unfetchable gs:// image url %q: %s", out, u, body)
				}
			}
			if !strings.Contains(string(body), "cat.png") || !strings.Contains(string(body), "gs://my-bucket/photos/cat.png") {
				t.Errorf("%s: expected text placeholder carrying the original reference, got %s", out, body)
			}
			if !strings.Contains(string(body), "attachment omitted") {
				t.Errorf("%s: expected downgrade placeholder, got %s", out, body)
			}
			if !strings.Contains(string(body), "please inspect the attachment") {
				t.Errorf("%s: adjacent client text lost: %s", out, body)
			}
			r362dcRequireDowngradeNote(t, notes, "image")
		})
	}
}

// TestR362DCPrivateSchemeImageToGemini：ftp:// / file:// 的 URL-only 图片投给
// gemini 不得写进 fileData.fileUri（只认 http(s) 与 gs://），应降级+注记。
func TestR362DCPrivateSchemeImageToGemini(t *testing.T) {
	for _, tc := range []struct{ name, url string }{
		{"ftp", "ftp://files.example.com/cat.png"},
		{"file", "file:///etc/cat.png"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := `{"model":"gpt-4o","messages":[{"role":"user","content":[{"type":"text","text":"see"},{"type":"image_url","image_url":{"url":"` + tc.url + `"}}]}]}`
			req := r362dcDecode(t, codec.ProtocolChatCompletions, src)
			body, notes := r362dcEncode(t, codec.ProtocolGemini, req)
			for _, u := range r362dcGeminiFileURIs(t, body) {
				if r362dcPrivateScheme(u) {
					t.Errorf("gemini emitted unfetchable fileUri %q: %s", u, body)
				}
			}
			if !strings.Contains(string(body), "attachment omitted") || !strings.Contains(string(body), tc.url) {
				t.Errorf("gemini: expected placeholder carrying %s, got %s", tc.url, body)
			}
			if !strings.Contains(string(body), "see") {
				t.Errorf("gemini: adjacent client text lost: %s", body)
			}
			r362dcRequireDowngradeNote(t, notes, "image")
		})
	}
}

// TestR362DCInlineBase64WinsOverPrivateSchemeURL：内联字节在手时，对四家都
// 不可拉取的私有 scheme URL（ftp://）不得优先于 base64 被写出去——chat/responses
// 回落 data URI，gemini 回落 inlineData，请求体里不再出现私有 URL。anthropic
// 对照组（r275wb 既有口径）。注意 gs:// 对 gemini 是原生可拉取 scheme，故此处
// 用 ftp:// 才能对四家统一断言「字节优先」；gs:// 投 OpenAI 系的缺陷另由
// TestR362DCGeminiGCSImageToOpenAIFamily 覆盖。
func TestR362DCInlineBase64WinsOverPrivateSchemeURL(t *testing.T) {
	req := &ir.Request{
		Model: "gemini-2.5-pro",
		Messages: []ir.Message{{
			Role: ir.RoleUser,
			Content: []ir.Block{
				{Type: ir.BlockImage, Media: &ir.Media{
					MediaType: "image/png",
					URL:       "ftp://files.example.com/photos/cat.png",
					Data:      "aGVsbG8=",
				}},
				{Type: ir.BlockText, Text: "describe"},
			},
		}},
	}
	const dataURI = "data:image/png;base64,aGVsbG8="
	t.Run(codec.ProtocolChatCompletions, func(t *testing.T) {
		body, _ := r362dcEncode(t, codec.ProtocolChatCompletions, req)
		urls := r362dcChatImageURLs(t, body)
		if len(urls) != 1 || urls[0] != dataURI {
			t.Errorf("chat image urls = %v, want [%s]", urls, dataURI)
		}
		if strings.Contains(string(body), "ftp://") {
			t.Errorf("chat body still carries private ftp:// url: %s", body)
		}
	})
	t.Run(codec.ProtocolResponses, func(t *testing.T) {
		body, _ := r362dcEncode(t, codec.ProtocolResponses, req)
		urls := r362dcResponsesImageURLs(t, body)
		if len(urls) != 1 || urls[0] != dataURI {
			t.Errorf("responses image urls = %v, want [%s]", urls, dataURI)
		}
		if strings.Contains(string(body), "ftp://") {
			t.Errorf("responses body still carries private ftp:// url: %s", body)
		}
	})
	t.Run(codec.ProtocolGemini, func(t *testing.T) {
		body, _ := r362dcEncode(t, codec.ProtocolGemini, req)
		if len(r362dcGeminiFileURIs(t, body)) != 0 {
			t.Errorf("gemini must fall back to inlineData, got fileData: %s", body)
		}
		if !strings.Contains(string(body), `"inlineData"`) || !strings.Contains(string(body), `"data":"aGVsbG8="`) {
			t.Errorf("gemini: expected inlineData with the inline bytes, got %s", body)
		}
		if strings.Contains(string(body), "ftp://") {
			t.Errorf("gemini body still carries private ftp:// url: %s", body)
		}
	})
	t.Run(codec.ProtocolAnthropic+"-control", func(t *testing.T) {
		clone := req.Clone()
		clone.Model = "claude-sonnet-4-5"
		body, _ := r362dcEncode(t, codec.ProtocolAnthropic, clone)
		if !strings.Contains(string(body), `"type":"base64"`) || !strings.Contains(string(body), `"data":"aGVsbG8="`) {
			t.Errorf("anthropic control: expected base64 source, got %s", body)
		}
		if strings.Contains(string(body), "ftp://") {
			t.Errorf("anthropic control body carries private url: %s", body)
		}
	})
}

// TestR362DCNonImagePrivateSchemeToGemini：非图片媒体（PDF）的 ftp:// URL-only
// 引用投给 gemini 同样不得直传；chat 目标既有「非图片不能凭 URL 投递」降级注记
// 保持不变（对照组，pre/post 都过）。
func TestR362DCNonImagePrivateSchemeToGemini(t *testing.T) {
	src := `{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"read this"},{"fileData":{"mimeType":"application/pdf","fileUri":"ftp://files.example.com/reports/q3.pdf"}}]}]}`
	req := r362dcDecode(t, codec.ProtocolGemini, src)
	t.Run("gemini", func(t *testing.T) {
		body, notes := r362dcEncode(t, codec.ProtocolGemini, req)
		for _, u := range r362dcGeminiFileURIs(t, body) {
			if r362dcPrivateScheme(u) {
				t.Errorf("gemini emitted unfetchable fileUri %q: %s", u, body)
			}
		}
		if !strings.Contains(string(body), "attachment omitted") || !strings.Contains(string(body), "q3.pdf") {
			t.Errorf("gemini: expected placeholder carrying q3.pdf, got %s", body)
		}
		r362dcRequireDowngradeNote(t, notes, "document")
	})
	t.Run("chat-control", func(t *testing.T) {
		body, notes := r362dcEncode(t, codec.ProtocolChatCompletions, req)
		if !strings.Contains(string(body), "attachment omitted") || !strings.Contains(string(body), "q3.pdf") {
			t.Errorf("chat control: expected existing url-only downgrade, got %s", body)
		}
		if len(notes) != 1 || !strings.Contains(notes[0], "cannot deliver non-image media by reference") {
			t.Errorf("chat control: expected exactly the existing non-image url note, got %v", notes)
		}
	})
}

// TestR362DCFetchableURLControls：可拉取的引用照常直传、零注记（pre/post 都过）。
// http(s) 三族直传；gs:// 是 gemini 原生；data: URI 是 OpenAI 系内联载体。
func TestR362DCFetchableURLControls(t *testing.T) {
	httpsSrc := `{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"fileData":{"mimeType":"image/png","fileUri":"https://example.com/cat.png"}}]}]}`
	req := r362dcDecode(t, codec.ProtocolGemini, httpsSrc)
	t.Run("https-chat", func(t *testing.T) {
		body, notes := r362dcEncode(t, codec.ProtocolChatCompletions, req)
		urls := r362dcChatImageURLs(t, body)
		if len(urls) != 1 || urls[0] != "https://example.com/cat.png" {
			t.Errorf("chat https urls = %v", urls)
		}
		if len(notes) != 0 {
			t.Errorf("chat https control notes = %v, want none", notes)
		}
	})
	t.Run("https-responses", func(t *testing.T) {
		body, notes := r362dcEncode(t, codec.ProtocolResponses, req)
		urls := r362dcResponsesImageURLs(t, body)
		if len(urls) != 1 || urls[0] != "https://example.com/cat.png" {
			t.Errorf("responses https urls = %v", urls)
		}
		if len(notes) != 0 {
			t.Errorf("responses https control notes = %v, want none", notes)
		}
	})
	t.Run("https-gemini", func(t *testing.T) {
		body, notes := r362dcEncode(t, codec.ProtocolGemini, req)
		urls := r362dcGeminiFileURIs(t, body)
		if len(urls) != 1 || urls[0] != "https://example.com/cat.png" {
			t.Errorf("gemini https urls = %v", urls)
		}
		if len(notes) != 0 {
			t.Errorf("gemini https control notes = %v, want none", notes)
		}
	})
	t.Run("gcs-gemini-native", func(t *testing.T) {
		greq := r362dcDecode(t, codec.ProtocolGemini, r362dcGeminiGCSImageBody)
		body, notes := r362dcEncode(t, codec.ProtocolGemini, greq)
		urls := r362dcGeminiFileURIs(t, body)
		if len(urls) != 1 || urls[0] != "gs://my-bucket/photos/cat.png" {
			t.Errorf("gemini native gs:// urls = %v", urls)
		}
		if len(notes) != 0 {
			t.Errorf("gemini native gs:// control notes = %v, want none", notes)
		}
	})
	t.Run("datauri-chat", func(t *testing.T) {
		src := `{"model":"gpt-4o","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,aGVsbG8="}}]}]}`
		dreq := r362dcDecode(t, codec.ProtocolChatCompletions, src)
		body, notes := r362dcEncode(t, codec.ProtocolChatCompletions, dreq)
		urls := r362dcChatImageURLs(t, body)
		if len(urls) != 1 || urls[0] != "data:image/png;base64,aGVsbG8=" {
			t.Errorf("chat data uri urls = %v", urls)
		}
		if len(notes) != 0 {
			t.Errorf("chat data uri control notes = %v, want none", notes)
		}
	})
	t.Run("datauri-responses", func(t *testing.T) {
		src := `{"model":"gpt-4o","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,aGVsbG8="}}]}]}`
		dreq := r362dcDecode(t, codec.ProtocolChatCompletions, src)
		body, notes := r362dcEncode(t, codec.ProtocolResponses, dreq)
		urls := r362dcResponsesImageURLs(t, body)
		if len(urls) != 1 || urls[0] != "data:image/png;base64,aGVsbG8=" {
			t.Errorf("responses data uri urls = %v", urls)
		}
		if len(notes) != 0 {
			t.Errorf("responses data uri control notes = %v, want none", notes)
		}
	})
}
