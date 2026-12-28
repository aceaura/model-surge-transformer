// Placement: backend/codec/chatcompletions/r314ub_gaaaa_responses_replay_test.go
// Package:   chatcompletions_test
//
// R314UB (W20 Lane B): Chat Completions 入站 reasoning_details 里 gAAAA 前缀的
// OpenAI Responses 加密推理密文此前被静默丢弃（既不冒标 Anthropic redacted，也
// 没有任何 IR 落点），多轮回放到 Responses 时 encrypted_content 蒸发、推理链断裂。
// 修复：按 responses 族签名还原成纯签名思考块（SignatureFrom=responses），
// responses 出站同族回放 encrypted_content；异族出站由 ForeignSignature 剥离留注记，
// 绝不冒标为 Anthropic redacted_thinking（r211/r215 红线）。
package chatcompletions_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/bridge"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// r314ubPayload 是 Fernet 风格（gAAAA 前缀）的 OpenAI Responses 密文样例。
const r314ubPayload = "gAAAAABp1x9Qw2Vt7Kk3Rm8Zc0Yf5Hd2Lq6Ns4Ua9Gb3Jc7Xd0Ef2Kh8Ml5Np1Qr6St3Uv0Wx2Yz4Ab7Cd9Ef1Gh3Ij5Kl7Mn9Op2Qr4St6Uv8Wx0Yz2Ab4Cd6Ef8Gh0Ij"

func r314ubChatRespBody(details string) string {
	return `{"id":"chatcmpl-r314ub","object":"chat.completion","created":1,"model":"gpt-5","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"ok","reasoning_content":"plan text","reasoning_details":[` + details + `]}}],"usage":{"prompt_tokens":5,"completion_tokens":10,"total_tokens":15}}`
}

func r314ubDecodeChatResp(t *testing.T, body string) *ir.Response {
	t.Helper()
	oc, ok := codec.Outbound(codec.ProtocolChatCompletions)
	if !ok {
		t.Fatal("chatcompletions outbound missing")
	}
	resp, _, err := oc.(codec.LossyResponseDecoder).DecodeResponseLossy([]byte(body))
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	return resp
}

func r314ubChatReqBody(details string) string {
	return `{"model":"gpt-5","messages":[{"role":"user","content":"hi"},{"role":"assistant","content":"ans","reasoning_details":[` + details + `]},{"role":"user","content":"next"}]}`
}

func r314ubDecodeChatReq(t *testing.T, body string) *ir.Request {
	t.Helper()
	ic, ok := codec.Inbound(codec.ProtocolChatCompletions)
	if !ok {
		t.Fatal("chatcompletions inbound missing")
	}
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("chat DecodeRequest: %v", err)
	}
	return req
}

// r314ubReplayToResponses 把解码出的助手历史回放成 Responses 请求体。
func r314ubReplayToResponses(t *testing.T, req *ir.Request) map[string]any {
	t.Helper()
	oc, ok := codec.Outbound(codec.ProtocolResponses)
	if !ok {
		t.Fatal("responses outbound missing")
	}
	body, _, err := oc.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("responses EncodeRequestLossy: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func r314ubFindEncryptedReasoningItem(t *testing.T, m map[string]any) map[string]any {
	t.Helper()
	items, _ := m["input"].([]any)
	for _, it := range items {
		obj, _ := it.(map[string]any)
		if obj == nil || obj["type"] != "reasoning" {
			continue
		}
		if ec, _ := obj["encrypted_content"].(string); ec != "" {
			return obj
		}
	}
	return nil
}

func r314ubRunStream(t *testing.T, downProto string, frames []string) (string, *ir.Response) {
	t.Helper()
	up, ok := codec.Outbound(codec.ProtocolChatCompletions)
	if !ok {
		t.Fatal("chatcompletions outbound missing")
	}
	down, ok := codec.Inbound(downProto)
	if !ok {
		t.Fatalf("inbound %s missing", downProto)
	}
	req := &ir.Request{Model: "claude-test"}
	if downProto == codec.ProtocolResponses {
		req = &ir.Request{Model: "gpt-5"}
	}
	br := bridge.New(up.NewStreamDecoder(), down.NewStreamEncoder(req))
	var sb strings.Builder
	feed := func(raw string) {
		out, err := br.Feed("", raw)
		if err != nil {
			t.Fatalf("bridge Feed err on %s: %v", raw, err)
		}
		for _, f := range out {
			sb.Write(f)
			if len(f) == 0 || f[len(f)-1] != '\n' {
				sb.WriteByte('\n')
			}
		}
	}
	for _, raw := range frames {
		feed(raw)
	}
	for _, f := range br.Finish() {
		sb.Write(f)
		if len(f) == 0 || f[len(f)-1] != '\n' {
			sb.WriteByte('\n')
		}
	}
	sd := up.NewStreamDecoder()
	var agg ir.Aggregator
	for _, raw := range frames {
		evs, err := sd.Feed("", raw)
		if err != nil {
			t.Fatalf("stream Feed err: %v", err)
		}
		for _, ev := range evs {
			agg.Add(ev)
		}
	}
	for _, ev := range sd.Finish() {
		agg.Add(ev)
	}
	return sb.String(), agg.Response()
}

func r314ubStreamFrames(details string) []string {
	return []string{
		`{"id":"chatcmpl-r314ub-s","object":"chat.completion","created":1,"model":"gpt-5","choices":[{"index":0,"delta":{"role":"assistant"}}]}`,
		`{"id":"chatcmpl-r314ub-s","object":"chat.completion","created":1,"model":"gpt-5","choices":[{"index":0,"delta":{"reasoning_details":[` + details + `]}}]}`,
		`{"id":"chatcmpl-r314ub-s","object":"chat.completion","created":1,"model":"gpt-5","choices":[{"index":0,"delta":{"reasoning_content":"plain thought"}}]}`,
		`{"id":"chatcmpl-r314ub-s","object":"chat.completion","created":1,"model":"gpt-5","choices":[{"index":0,"delta":{"content":"hello"}}]}`,
		`{"id":"chatcmpl-r314ub-s","object":"chat.completion","created":1,"model":"gpt-5","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		`[DONE]`,
	}
}

// TestR314UBGAAAAReplayIRPreservesResponsesCredential 锁定非流式响应解码：
// gAAAA 密文必须落进 IR 思考块（responses 族签名、非 redacted）。
func TestR314UBGAAAAReplayIRPreservesResponsesCredential(t *testing.T) {
	resp := r314ubDecodeChatResp(t, r314ubChatRespBody(`{"type":"reasoning.encrypted","data":"`+r314ubPayload+`"}`))
	found := false
	for _, b := range resp.Content {
		if b.Type != ir.BlockThinking || b.Thinking == nil {
			continue
		}
		if b.Thinking.Redacted && b.Thinking.RedactedData == r314ubPayload {
			t.Fatalf("gAAAA ciphertext misclaimed as Anthropic redacted_thinking")
		}
		if b.Thinking.Signature == r314ubPayload {
			found = true
			if b.Thinking.SignatureFrom != codec.ProtocolResponses {
				t.Errorf("SignatureFrom = %q, want responses", b.Thinking.SignatureFrom)
			}
			if b.Thinking.Redacted {
				t.Errorf("responses credential must not be marked redacted")
			}
		}
	}
	if !found {
		t.Fatalf("gAAAA encrypted reasoning credential dropped from IR (no thinking block carries it); reasoning chain cannot replay")
	}
}

// TestR314UBGAAAAReplayToResponsesEncryptedContent 锁定多轮回放线格式：
// 助手历史里的 gAAAA 密文必须编成 Responses reasoning item 的 encrypted_content。
func TestR314UBGAAAAReplayToResponsesEncryptedContent(t *testing.T) {
	req := r314ubDecodeChatReq(t, r314ubChatReqBody(`{"type":"reasoning.encrypted","data":"`+r314ubPayload+`"}`))
	m := r314ubReplayToResponses(t, req)
	item := r314ubFindEncryptedReasoningItem(t, m)
	if item == nil {
		t.Fatalf("responses request has no reasoning item with encrypted_content; gAAAA credential lost on replay: %v", m["input"])
	}
	if ec, _ := item["encrypted_content"].(string); ec != r314ubPayload {
		t.Errorf("encrypted_content = %q, want the original gAAAA payload", ec)
	}
	if _, ok := item["summary"]; !ok {
		t.Errorf("reasoning item missing required summary key: %v", item)
	}
}

// TestR314UBGAAAANotAnthropicRedacted 是红线对照：gAAAA 密文绝不冒标为
// Anthropic redacted_thinking（修复前后都必须成立）。
func TestR314UBGAAAANotAnthropicRedacted(t *testing.T) {
	req := r314ubDecodeChatReq(t, r314ubChatReqBody(`{"type":"reasoning.encrypted","data":"`+r314ubPayload+`"}`))
	oc, _ := codec.Outbound(codec.ProtocolAnthropic)
	body, _, err := oc.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("anthropic EncodeRequestLossy: %v", err)
	}
	if strings.Contains(string(body), "redacted_thinking") && strings.Contains(string(body), r314ubPayload) {
		t.Fatalf("gAAAA ciphertext misclaimed as Anthropic redacted_thinking: %s", body)
	}
	if strings.Contains(string(body), `"signature":"`+r314ubPayload+`"`) {
		t.Fatalf("gAAAA ciphertext leaked into anthropic thinking.signature: %s", body)
	}
}

// TestR314UBGAAAAStreamToResponsesEncryptedContent 锁定流式路径：gAAAA 增量
// 必须经 IR 思考块回放成 Responses 流里的 encrypted_content。
func TestR314UBGAAAAStreamToResponsesEncryptedContent(t *testing.T) {
	sse, resp := r314ubRunStream(t, codec.ProtocolResponses, r314ubStreamFrames(`{"type":"reasoning.encrypted","data":"`+r314ubPayload+`"}`))
	if !strings.Contains(sse, `"encrypted_content":"`+r314ubPayload+`"`) {
		t.Fatalf("responses SSE missing encrypted_content replay of gAAAA credential:\n%s", sse)
	}
	found := false
	for _, b := range resp.Content {
		if b.Type == ir.BlockThinking && b.Thinking != nil && b.Thinking.Signature == r314ubPayload &&
			b.Thinking.SignatureFrom == codec.ProtocolResponses && !b.Thinking.Redacted {
			found = true
		}
	}
	if !found {
		t.Fatalf("aggregated IR missing responses-family thinking signature block")
	}
}

// TestR314UBGAAAAStreamAnthropicExcluded 是红线对照（镜像 r215）：chat→anthropic
// 流里 gAAAA 密文不得变成 redacted_thinking，也不得出现在任何帧里。
func TestR314UBGAAAAStreamAnthropicExcluded(t *testing.T) {
	sse, resp := r314ubRunStream(t, codec.ProtocolAnthropic, r314ubStreamFrames(`{"type":"reasoning.encrypted","data":"`+r314ubPayload+`"}`))
	if strings.Contains(sse, "redacted_thinking") || strings.Contains(sse, r314ubPayload) {
		t.Fatalf("gAAAA ciphertext must not reach anthropic SSE:\n%s", sse)
	}
	var thought string
	for _, b := range resp.Content {
		if b.Type == ir.BlockThinking && b.Thinking != nil {
			thought += b.Thinking.Text
		}
	}
	if thought != "plain thought" {
		t.Fatalf("thinking text = %q, want plain thought", thought)
	}
}

// TestR314UBAnthropicEncryptedStillRedacted 是正向对照：非 gAAAA 的 Anthropic
// encrypted data 仍按 redacted_thinking 还原（修复不得误伤既有契约）。
func TestR314UBAnthropicEncryptedStillRedacted(t *testing.T) {
	req := r314ubDecodeChatReq(t, r314ubChatReqBody(`{"type":"reasoning.encrypted","data":"ENC_BLOB_R314UB"}`))
	var asst *ir.Message
	for i := range req.Messages {
		if req.Messages[i].Role == ir.RoleAssistant {
			asst = &req.Messages[i]
			break
		}
	}
	if asst == nil {
		t.Fatal("assistant history missing")
	}
	found := false
	for _, b := range asst.Content {
		if b.Type == ir.BlockThinking && b.Thinking != nil && b.Thinking.Redacted && b.Thinking.RedactedData == "ENC_BLOB_R314UB" {
			found = true
		}
	}
	if !found {
		t.Fatalf("anthropic encrypted data no longer restored as redacted_thinking: %+v", asst.Content)
	}
	oc, _ := codec.Outbound(codec.ProtocolAnthropic)
	body, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("anthropic EncodeRequest: %v", err)
	}
	if !strings.Contains(string(body), `"type":"redacted_thinking"`) || !strings.Contains(string(body), "ENC_BLOB_R314UB") {
		t.Fatalf("anthropic request missing redacted_thinking replay: %s", body)
	}
}
