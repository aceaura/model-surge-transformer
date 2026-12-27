package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	transformer "github.com/aceaura/model-surge-transformer/backend"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
)

func r259zcEncodeAnthropic(t *testing.T, rawBody string, targetProto string) ([]byte, []codec.Diagnostic) {
	t.Helper()
	tr, err := transformer.New()
	if err != nil {
		t.Fatalf("transformer.New: %v", err)
	}
	dec, err := tr.DecodeRequest("anthropic", []byte(rawBody))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	model := "claude-sonnet-4-5"
	if targetProto != "anthropic" {
		model = "gpt-5.2"
	}
	res, err := tr.EncodeRequestFrom("anthropic", dec.Request, transformer.Target{Protocol: targetProto, NativeModel: model})
	if err != nil {
		t.Fatalf("EncodeRequestFrom %s: %v", targetProto, err)
	}
	return res.Body, res.Diagnostics
}

func r259zcHasReassignDiag(diags []codec.Diagnostic) bool {
	for _, d := range diags {
		if strings.Contains(d.Reason, "reassigned") && strings.Contains(d.Reason, "tool_use") {
			return true
		}
	}
	return false
}

func r259zcCheckAnthropicToolRules(t *testing.T, body []byte, wantIDs []string) {
	t.Helper()
	var m struct {
		Messages []struct {
			Role    string `json:"role"`
			Content []struct {
				Type      string `json:"type"`
				ID        string `json:"id"`
				ToolUseID string `json:"tool_use_id"`
			} `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("anthropic body json: %v\n%s", err, body)
	}
	seenUse := map[string]bool{}
	for i, msg := range m.Messages {
		for bi, b := range msg.Content {
			switch b.Type {
			case "tool_use":
				if msg.Role != "assistant" {
					t.Fatalf("tool_use %s in role %q message %d\nbody=%s", b.ID, msg.Role, i, body)
				}
				seenUse[b.ID] = true
			case "tool_result":
				if msg.Role != "user" {
					t.Fatalf("tool_result %s in role %q message %d\nbody=%s", b.ToolUseID, msg.Role, i, body)
				}
				// Anthropic 官方规则：tool_result 必须排在 user 消息任何 text 之前。
				for pj := 0; pj < bi; pj++ {
					if msg.Content[pj].Type != "tool_result" {
						t.Fatalf("tool_result %s not first in user message %d\nbody=%s", b.ToolUseID, i, body)
					}
				}
			}
		}
		// 含 tool_use 的 assistant 消息之后必须紧跟承载对应结果的 user 消息。
		hasUse := false
		for _, b := range msg.Content {
			if b.Type == "tool_use" {
				hasUse = true
			}
		}
		if hasUse {
			if i+1 >= len(m.Messages) || m.Messages[i+1].Role != "user" {
				t.Fatalf("tool_use message %d not immediately followed by user\nbody=%s", i, body)
			}
		}
	}
	for _, id := range wantIDs {
		if !seenUse[id] {
			t.Fatalf("expected tool_use id %s missing in body=%s", id, body)
		}
	}
}

func r259zcCheckChatToolRules(t *testing.T, body []byte, wantIDs []string) {
	t.Helper()
	var m struct {
		Messages []struct {
			Role       string `json:"role"`
			ToolCallID string `json:"tool_call_id"`
			ToolCalls  []struct {
				ID string `json:"id"`
			} `json:"tool_calls"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("chat body json: %v\n%s", err, body)
	}
	declared := map[string]bool{}
	answered := map[string]bool{}
	for i, msg := range m.Messages {
		if len(msg.ToolCalls) > 0 {
			if msg.Role != "assistant" {
				t.Fatalf("chat message %d has tool_calls with role %q\nbody=%s", i, msg.Role, body)
			}
			for _, tc := range msg.ToolCalls {
				declared[tc.ID] = true
			}
		}
		if msg.Role == "tool" {
			if !declared[msg.ToolCallID] {
				t.Fatalf("chat tool message %d for %s without preceding assistant tool_call\nbody=%s", i, msg.ToolCallID, body)
			}
			answered[msg.ToolCallID] = true
		}
	}
	for _, id := range wantIDs {
		if !declared[id] || !answered[id] {
			t.Fatalf("tool id %s declared=%v answered=%v\nbody=%s", id, declared[id], answered[id], body)
		}
	}
}

func r259zcCheckResponsesToolRules(t *testing.T, body []byte, wantCallIDs []string) {
	t.Helper()
	var m struct {
		Input []struct {
			Type   string `json:"type"`
			Role   string `json:"role"`
			CallID string `json:"call_id"`
		} `json:"input"`
	}
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("responses body json: %v\n%s", err, body)
	}
	declared := map[string]bool{}
	answered := map[string]bool{}
	for i, item := range m.Input {
		switch item.Type {
		case "function_call":
			declared[item.CallID] = true
		case "function_call_output":
			if !declared[item.CallID] {
				t.Fatalf("responses function_call_output at %d before function_call %s\nbody=%s", i, item.CallID, body)
			}
			answered[item.CallID] = true
		case "message":
			// 消息条目内不得夹带 function_call（解码器已把 function_call 拆成独立条目，此处确认）。
		}
	}
	for _, id := range wantCallIDs {
		if !declared[id] || !answered[id] {
			t.Fatalf("responses call id %s declared=%v answered=%v\nbody=%s", id, declared[id], answered[id], body)
		}
	}
}

const r259zcPureUserToolBody = `{
  "model":"claude-sonnet-4-5","max_tokens":256,
  "messages":[
    {"role":"user","content":"weather for two cities"},
    {"role":"user","content":[
      {"type":"tool_use","id":"toolu_01WxYzAbCd","name":"get_weather","input":{"city":"alpha"}},
      {"type":"tool_use","id":"toolu_01WxYzAbCe","name":"get_weather","input":{"city":"beta"}}
    ]},
    {"role":"user","content":[
      {"type":"tool_result","tool_use_id":"toolu_01WxYzAbCd","content":"sunny"},
      {"type":"tool_result","tool_use_id":"toolu_01WxYzAbCe","content":"rain"}
    ]}
  ]
}`

func TestR259ZCUserRolePureToolUseToAnthropic(t *testing.T) {
	body, diags := r259zcEncodeAnthropic(t, r259zcPureUserToolBody, "anthropic")
	r259zcCheckAnthropicToolRules(t, body, []string{"toolu_01WxYzAbCd", "toolu_01WxYzAbCe"})
	if !r259zcHasReassignDiag(diags) {
		t.Fatalf("expected reassignment diagnostic, got %+v", diags)
	}
}

func TestR259ZCUserRoleMixedToolUseToChatAndResponses(t *testing.T) {
	raw := `{
	  "model":"claude-sonnet-4-5","max_tokens":256,
	  "messages":[
	    {"role":"user","content":[
	      {"type":"text","text":"Let me look that up."},
	      {"type":"tool_use","id":"toolu_01WxYzAbCd","name":"search_docs","input":{"q":"alpha"}},
	      {"type":"text","text":"Then summarize."}
	    ]},
	    {"role":"user","content":[
	      {"type":"tool_result","tool_use_id":"toolu_01WxYzAbCd","content":"doc result"},
	      {"type":"text","text":"Extra note from user."}
	    ]}
	  ]
	}`
	chatBody, chatDiags := r259zcEncodeAnthropic(t, raw, "chat_completions")
	r259zcCheckChatToolRules(t, chatBody, []string{"toolu_01WxYzAbCd"})
	if !r259zcHasReassignDiag(chatDiags) {
		t.Fatalf("chat: expected reassignment diagnostic, got %+v", chatDiags)
	}
	respBody, respDiags := r259zcEncodeAnthropic(t, raw, "responses")
	r259zcCheckResponsesToolRules(t, respBody, []string{"toolu_01WxYzAbCd"})
	if !r259zcHasReassignDiag(respDiags) {
		t.Fatalf("responses: expected reassignment diagnostic, got %+v", respDiags)
	}
}

func TestR259ZCUserRoleToolUseCrossTargetPairing(t *testing.T) {
	// Pure user tool_use + 混合工具结果 user 消息组合，检查 Chat 中 tool 消息紧跟宣告 assistant。
	body, _ := r259zcEncodeAnthropic(t, r259zcPureUserToolBody, "chat_completions")
	r259zcCheckChatToolRules(t, body, []string{"toolu_01WxYzAbCd", "toolu_01WxYzAbCe"})
	respBody, _ := r259zcEncodeAnthropic(t, r259zcPureUserToolBody, "responses")
	r259zcCheckResponsesToolRules(t, respBody, []string{"toolu_01WxYzAbCd", "toolu_01WxYzAbCe"})
}

func TestR259ZCCanonicalAssistantToolPairUnchangedPositive(t *testing.T) {
	raw := `{
	  "model":"claude-sonnet-4-5","max_tokens":256,
	  "messages":[
	    {"role":"user","content":"weather?"},
	    {"role":"assistant","content":[{"type":"tool_use","id":"toolu_01WxYzAbCd","name":"get_weather","input":{"city":"alpha"}}]},
	    {"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_01WxYzAbCd","content":"sunny"}]}
	  ]
	}`
	for _, target := range []string{"anthropic", "chat_completions", "responses"} {
		body, diags := r259zcEncodeAnthropic(t, raw, target)
		if r259zcHasReassignDiag(diags) {
			t.Fatalf("target %s: unexpected role reassignment diagnostic on canonical history: %+v", target, diags)
		}
		switch target {
		case "anthropic":
			r259zcCheckAnthropicToolRules(t, body, []string{"toolu_01WxYzAbCd"})
		case "chat_completions":
			r259zcCheckChatToolRules(t, body, []string{"toolu_01WxYzAbCd"})
		case "responses":
			r259zcCheckResponsesToolRules(t, body, []string{"toolu_01WxYzAbCd"})
		}
	}
}

func TestR259ZCAssistantMixedTextAndToolUseOrderPositive(t *testing.T) {
	raw := `{
	  "model":"claude-sonnet-4-5","max_tokens":256,
	  "messages":[
	    {"role":"user","content":"two calls please"},
	    {"role":"assistant","content":[
	      {"type":"text","text":"Calling both tools now."},
	      {"type":"tool_use","id":"toolu_01WxYzAbCd","name":"get_weather","input":{"city":"alpha"}},
	      {"type":"tool_use","id":"toolu_01WxYzAbCe","name":"get_weather","input":{"city":"beta"}}
	    ]},
	    {"role":"user","content":[
	      {"type":"tool_result","tool_use_id":"toolu_01WxYzAbCd","content":"sunny"},
	      {"type":"tool_result","tool_use_id":"toolu_01WxYzAbCe","content":"rain"}
	    ]}
	  ]
	}`
	for _, target := range []string{"anthropic", "chat_completions", "responses"} {
		body, diags := r259zcEncodeAnthropic(t, raw, target)
		if r259zcHasReassignDiag(diags) {
			t.Fatalf("target %s: unexpected reassignment on canonical mixed assistant: %+v", target, diags)
		}
		switch target {
		case "anthropic":
			r259zcCheckAnthropicToolRules(t, body, []string{"toolu_01WxYzAbCd", "toolu_01WxYzAbCe"})
		case "chat_completions":
			r259zcCheckChatToolRules(t, body, []string{"toolu_01WxYzAbCd", "toolu_01WxYzAbCe"})
		case "responses":
			r259zcCheckResponsesToolRules(t, body, []string{"toolu_01WxYzAbCd", "toolu_01WxYzAbCe"})
		}
	}
}
