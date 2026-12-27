package codec_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/bridge"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// R8-10：仅安全枚举（Anthropic refusal / Responses content_filter）进 ContentFilter。
// compaction 同族回写、schema_enforcement_failed 与两协议未知停因不冒充 content_filter/refusal。
func TestR31StopReasonNonSafetyMappingAndWriteback(t *testing.T) {
	ocAnth, _ := codec.Outbound("anthropic")
	ocResp, _ := codec.Outbound("responses")
	icAnth, _ := codec.Inbound("anthropic")
	icChat, _ := codec.Inbound("chat_completions")
	icResp, _ := codec.Inbound("responses")
	icGem, _ := codec.Inbound("gemini")

	decodeAnth := func(sr string) *ir.Response {
		body := []byte(`{"id":"msg_1","type":"message","role":"assistant","model":"claude-1","content":[{"type":"text","text":"ok"}],"stop_reason":"` + sr + `","usage":{"input_tokens":5,"output_tokens":3}}`)
		r, err := ocAnth.DecodeResponse(body)
		if err != nil {
			t.Fatalf("decode anthropic %s: %v", sr, err)
		}
		return r
	}

	encodeAnthStop := func(r *ir.Response) string {
		b, err := icAnth.EncodeResponse(r)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		return m["stop_reason"].(string)
	}
	encodeChatStop := func(r *ir.Response) string {
		b, err := icChat.EncodeResponse(r)
		if err != nil {
			t.Fatal(err)
		}
		var m struct {
			Choices []struct {
				FinishReason string `json:"finish_reason"`
			} `json:"choices"`
		}
		_ = json.Unmarshal(b, &m)
		return m.Choices[0].FinishReason
	}

	// 1. compaction：同族原值回写，跨族普通结束而非 content_filter / length。
	c := decodeAnth("compaction")
	if c.StopReason != ir.StopCompaction {
		t.Fatalf("compaction decoded StopReason = %q, want %q", c.StopReason, ir.StopCompaction)
	}
	if got := encodeAnthStop(c); got != "compaction" {
		t.Errorf("compaction 同族回写 = %q, want compaction", got)
	}
	if got := encodeChatStop(c); got != "stop" {
		t.Errorf("compaction 到 Chat = %q, want stop", got)
	}
	if gb, err := icGem.EncodeResponse(c); err != nil || !strings.Contains(string(gb), `"finishReason":"STOP"`) {
		t.Errorf("compaction 到 Gemini 应为 STOP: %s err=%v", gb, err)
	}

	// 2. schema_enforcement_failed 与未知枚举：非安全 end_turn，绝不 refusal。
	for _, sr := range []string{"schema_enforcement_failed", "some_future_reason"} {
		r := decodeAnth(sr)
		if r.StopReason != ir.StopEndTurn {
			t.Errorf("%s decoded = %q, want end_turn", sr, r.StopReason)
		}
		if got := encodeAnthStop(r); got != "end_turn" {
			t.Errorf("%s 同族回写 = %q, want end_turn", sr, got)
		}
		if got := encodeChatStop(r); got != "stop" {
			t.Errorf("%s 到 Chat = %q, want stop", sr, got)
		}
	}

	// 3. 流式 Anthropic 非安全原枚举注记回带，refusal 安全枚举仍 content_filter 且无注记。
	for _, tc := range []struct {
		sr      string
		want    ir.StopReason
		wantNot bool
	}{
		{"schema_enforcement_failed", ir.StopEndTurn, true},
		{"brand_new_stop", ir.StopEndTurn, true},
		{"compaction", ir.StopCompaction, false},
		{"refusal", ir.StopContentFilter, false},
	} {
		raw := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"m1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"c\",\"content\":[],\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n" +
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"" + tc.sr + "\"}}\n\n" +
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
		s := bridge.New(ocAnth.NewStreamDecoder(), icAnth.NewStreamEncoder(&ir.Request{Model: "claude-1"}))
		sc := codec.NewFrameScanner(bytes.NewReader([]byte(raw)))
		for sc.Scan() {
			f := sc.Frame()
			if _, err := s.Feed(f.Event, f.Data); err != nil {
				t.Fatalf("bridge feed %s: %v", tc.sr, err)
			}
		}
		_ = s.Finish()
		ti := s.TerminalInfo()
		if ti.StopReason != tc.want {
			t.Errorf("stream %s StopReason = %q, want %q", tc.sr, ti.StopReason, tc.want)
		}
	}

	// 4. Responses 未知 incomplete_details.reason：status 仍 incomplete、reason 不伪造；content_filter 保留。
	for _, tc := range []struct {
		reason    string
		wantIR    ir.StopReason
		wantReasy string
	}{
		{"some_future_reason", ir.StopIncomplete, ""},
		{"reasoning_deadline_exceeded", ir.StopIncomplete, ""},
		{"content_filter", ir.StopContentFilter, "content_filter"},
		{"max_output_tokens", ir.StopMaxTokens, "max_output_tokens"},
	} {
		body := []byte(`{"id":"r1","object":"response","model":"gpt","status":"incomplete","output":[],` +
			`"incomplete_details":{"reason":"` + tc.reason + `"},"usage":{"input_tokens":5,"output_tokens":3,"total_tokens":8}}`)
		r, err := ocResp.DecodeResponse(body)
		if err != nil {
			t.Fatalf("responses decode %s: %v", tc.reason, err)
		}
		if r.StopReason != tc.wantIR {
			t.Errorf("responses %s IR StopReason = %q, want %q", tc.reason, r.StopReason, tc.wantIR)
		}
		outR, err := icResp.EncodeResponse(r)
		if err != nil {
			t.Fatal(err)
		}
		var rm map[string]any
		_ = json.Unmarshal(outR, &rm)
		wantStatus := "incomplete"
		if tc.wantIR == ir.StopMaxTokens {
			wantStatus = "incomplete"
		}
		if rm["status"] != wantStatus {
			t.Errorf("responses %s status = %v, want %s", tc.reason, rm["status"], wantStatus)
		}
		gotReason := ""
		if det, ok := rm["incomplete_details"].(map[string]any); ok {
			gotReason, _ = det["reason"].(string)
		}
		if gotReason != tc.wantReasy {
			t.Errorf("responses %s 回写 reason = %q, want %q (body=%s)", tc.reason, gotReason, tc.wantReasy, outR)
		}
		if tc.wantIR == ir.StopIncomplete {
			if got := encodeAnthStop(r); got != "max_tokens" {
				t.Errorf("StopIncomplete 到 Anthropic 应为非安全 max_tokens 而非 refusal，实得 %s", got)
			}
			if got := encodeChatStop(r); got != "length" {
				t.Errorf("StopIncomplete 到 Chat 应为非安全 length 而非 content_filter，实得 %s", got)
			}
		}
	}
}
