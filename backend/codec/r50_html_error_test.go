package codec

import (
	"strings"
	"testing"
)

func TestR50HTMLBodyUsesTitleAndKeepsRawBody(t *testing.T) {
	htmlBody := []byte(`<!DOCTYPE html><html><head><title>502 Bad Gateway &amp; upstream timeout</title></head><body><h1>502 Bad Gateway</h1><p>nginx/1.24.0</p></body></html>`)
	err := FallbackError(502, htmlBody)
	if err.Message != "upstream returned 502: 502 Bad Gateway & upstream timeout" {
		t.Fatalf("Message = %q", err.Message)
	}
	if strings.Contains(err.Message, "<") || strings.Contains(err.Message, "nginx") {
		t.Fatalf("HTML 标签泄漏进 message: %q", err.Message)
	}
	if err.RawBody != string(htmlBody) {
		t.Fatalf("RawBody 未保存原文: %q", err.RawBody)
	}

	// 无 <title> 的 HTML 页：只给纯状态文案。
	err2 := FallbackError(413, []byte(`<html><body>Request Entity Too Large</body></html>`))
	if err2.Message != "upstream returned 413" {
		t.Fatalf("无标题 HTML Message = %q, want %q", err2.Message, "upstream returned 413")
	}
	if err2.RawBody == "" {
		t.Fatal("无标题 HTML RawBody 为空")
	}
}

func TestR50PlainTextStatusMessageUnchangedAndJSONKeepsRawEmpty(t *testing.T) {
	got := StatusMessage(429, []byte("配额不足"))
	if got != "upstream returned 429: 配额不足" {
		t.Fatalf("纯文本 StatusMessage 被改: %q", got)
	}
	err := FallbackError(503, []byte(`{"error":{"message":"model overloaded"}}`))
	if err.RawBody != "" {
		t.Fatalf("已提取到 JSON message 时不应另存 RawBody: %q", err.RawBody)
	}
}

func TestR50RefineMessageExtractsEmbeddedHTMLTitle(t *testing.T) {
	got := RefineMessage(`<html><head><TITLE>Service Unavailable</TITLE></head><body>retry later</body></html>`)
	if got != "Service Unavailable" {
		t.Fatalf("RefineMessage HTML title = %q", got)
	}
	if got := RefineMessage("普通参数错误"); got != "普通参数错误" {
		t.Fatalf("普通消息被改: %q", got)
	}
}
