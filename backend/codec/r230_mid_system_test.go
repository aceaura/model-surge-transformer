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

func r227wJoinedBlocks(blocks []ir.Block) string {
	var sb strings.Builder
	for _, b := range blocks {
		if b.Type == ir.BlockText {
			sb.WriteString(b.Text)
			sb.WriteByte('\n')
		}
	}
	return sb.String()
}

func r227wFlatTextTurns(req *ir.Request) []string {
	var out []string
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.Type == ir.BlockText {
				out = append(out, b.Text)
			}
		}
	}
	return out
}

// 会话中段的 system/developer 消息必须留在原会话位置（内联为 user 的
// <system-reminder> 文本块），不能被上提进 req.System 排到整段对话最前。
func TestR227WChatMidConversationSystemStaysInPosition(t *testing.T) {
	body := []byte(`{"model":"gpt-5.1","messages":[
		{"role":"system","content":"Base rule"},
		{"role":"user","content":"Question one"},
		{"role":"developer","content":"Mid instruction"},
		{"role":"assistant","content":"Answer one"},
		{"role":"system","content":"Later rule"}
	]}`)
	ic, ok := codec.Inbound(codec.ProtocolChatCompletions)
	if !ok {
		t.Fatal("chat_completions inbound missing")
	}
	req, err := ic.DecodeRequest(body)
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	sysText := r227wJoinedBlocks(req.System)
	if !strings.Contains(sysText, "Base rule") {
		t.Errorf("leading system lost: %q", sysText)
	}
	if strings.Contains(sysText, "Mid instruction") || strings.Contains(sysText, "Later rule") {
		t.Errorf("mid-conversation system hoisted into req.System: %q", sysText)
	}
	turns := r227wFlatTextTurns(req)
	if len(turns) != 4 {
		t.Fatalf("expected 4 conversation text blocks, got %d: %q", len(turns), turns)
	}
	if turns[0] != "Question one" || turns[2] != "Answer one" {
		t.Errorf("conversation turns reordered: %q", turns)
	}
	for _, idx := range []int{1, 3} {
		if !strings.Contains(turns[idx], "<system-reminder>") {
			t.Errorf("mid-conversation block %d not wrapped in <system-reminder>: %q", idx, turns[idx])
		}
	}
	if !strings.Contains(turns[1], "Mid instruction") || !strings.Contains(turns[3], "Later rule") {
		t.Errorf("mid-conversation instructions out of position: %q", turns)
	}

	// 同族出站 Chat：第一条 message 仍是纯 system，中段指令出现在 user 角色且顺序正确。
	oc, _ := codec.Outbound(codec.ProtocolChatCompletions)
	enc, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("chat EncodeRequest: %v", err)
	}
	var cw struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(enc, &cw); err != nil {
		t.Fatalf("chat re-encode unmarshal: %v", err)
	}
	if len(cw.Messages) < 4 || cw.Messages[0].Role != "system" {
		t.Fatalf("unexpected chat message roles: %s", enc)
	}
	firstContent := string(cw.Messages[0].Content)
	if strings.Contains(firstContent, "Mid instruction") || strings.Contains(firstContent, "Later rule") {
		t.Errorf("chat top system contains mid-conversation instruction: %s", firstContent)
	}
	midIdx, answerIdx := -1, -1
	for i, m := range cw.Messages {
		s := string(m.Content)
		if strings.Contains(s, "Mid instruction") {
			midIdx = i
			if m.Role != "user" {
				t.Errorf("mid instruction role = %q, want user", m.Role)
			}
		}
		if strings.Contains(s, "Answer one") {
			answerIdx = i
		}
	}
	if midIdx <= 0 || answerIdx < 0 || midIdx >= answerIdx {
		t.Errorf("chat wire mid instruction position wrong: mid=%d answer=%d body=%s", midIdx, answerIdx, enc)
	}

	// 跨族 Anthropic：system 只含 Base rule，内联指令出现在 user 回合且早于 Answer one。
	antOut, _ := codec.Outbound(codec.ProtocolAnthropic)
	ab, err := antOut.EncodeRequest(req)
	if err != nil {
		t.Fatalf("anthropic EncodeRequest: %v", err)
	}
	var aw struct {
		System   json.RawMessage `json:"system"`
		Messages []struct {
			Role    string `json:"role"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(ab, &aw); err != nil {
		t.Fatalf("anthropic unmarshal: %v", err)
	}
	if strings.Contains(string(aw.System), "Mid instruction") || strings.Contains(string(aw.System), "Later rule") {
		t.Errorf("anthropic system leaked mid instruction: %s", aw.System)
	}
	midMsg, ansMsg := -1, -1
	for i, m := range aw.Messages {
		for _, c := range m.Content {
			if strings.Contains(c.Text, "Mid instruction") {
				midMsg = i
				if m.Role != "user" {
					t.Errorf("anthropic mid instruction role = %q", m.Role)
				}
			}
			if strings.Contains(c.Text, "Answer one") {
				ansMsg = i
			}
		}
	}
	if midMsg < 0 || ansMsg < 0 || midMsg >= ansMsg {
		t.Errorf("anthropic mid instruction position wrong: mid=%d ans=%d body=%s", midMsg, ansMsg, ab)
	}
}

func TestR227WResponsesMidConversationDeveloperStaysInPosition(t *testing.T) {
	body := []byte(`{"model":"gpt-5.1","instructions":"Top instructions","input":[
		{"type":"message","role":"system","content":[{"type":"input_text","text":"Second lead rule"}]},
		{"type":"message","role":"user","content":[{"type":"input_text","text":"U1"}]},
		{"type":"message","role":"developer","id":"msg_dev_mid_9","content":[{"type":"input_text","text":"Mid dev rule"}]},
		{"type":"message","role":"assistant","content":[{"type":"output_text","text":"A1"}]},
		{"type":"message","role":"system","content":[{"type":"input_text","text":"Late sys rule"}]}
	]}`)
	ic, _ := codec.Inbound(codec.ProtocolResponses)
	req, err := ic.DecodeRequest(body)
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	sysText := r227wJoinedBlocks(req.System)
	if !strings.Contains(sysText, "Top instructions") || !strings.Contains(sysText, "Second lead rule") {
		t.Errorf("leading instructions/system lost: %q", sysText)
	}
	if strings.Contains(sysText, "Mid dev rule") || strings.Contains(sysText, "Late sys rule") {
		t.Errorf("mid-conversation system/developer hoisted into req.System: %q", sysText)
	}
	turns := r227wFlatTextTurns(req)
	if len(turns) != 4 {
		t.Fatalf("expected 4 conversation text blocks, got %d: %q", len(turns), turns)
	}
	if turns[0] != "U1" || turns[2] != "A1" {
		t.Errorf("responses conversation order changed: %q", turns)
	}
	if !strings.Contains(turns[1], "Mid dev rule") || !strings.Contains(turns[1], "<system-reminder>") ||
		!strings.Contains(turns[3], "Late sys rule") || !strings.Contains(turns[3], "<system-reminder>") {
		t.Errorf("responses mid rules not inline at position: %q", turns)
	}
	// 内联块不得覆盖相邻消息的同族 ItemID。
	for _, m := range req.Messages {
		if m.ItemID == "msg_dev_mid_9" {
			t.Errorf("mid-conversation item id leaked onto inline user turn")
		}
	}

	// 跨族 Chat：Top instructions/Second lead rule 在 system 消息里，Mid dev rule 在后面的 user 消息。
	chatOut, _ := codec.Outbound(codec.ProtocolChatCompletions)
	cb, err := chatOut.EncodeRequest(req)
	if err != nil {
		t.Fatalf("chat EncodeRequest from responses: %v", err)
	}
	var cw struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(cb, &cw); err != nil || len(cw.Messages) < 3 {
		t.Fatalf("chat messages malformed: %v %s", err, cb)
	}
	if strings.Contains(string(cw.Messages[0].Content), "Mid dev rule") {
		t.Errorf("mid developer leaked into chat leading system: %s", cw.Messages[0].Content)
	}
	foundMid, foundA1 := false, false
	midAfterU1 := false
	seenU1 := false
	for _, m := range cw.Messages {
		s := string(m.Content)
		if strings.Contains(s, "U1") {
			seenU1 = true
		}
		if strings.Contains(s, "Mid dev rule") {
			foundMid = true
			midAfterU1 = seenU1 && m.Role == "user"
		}
		if strings.Contains(s, "A1") {
			foundA1 = true
			if !foundMid {
				t.Errorf("A1 appeared before Mid dev rule in chat wire")
			}
		}
	}
	if !foundMid || !foundA1 || !midAfterU1 {
		t.Errorf("chat wire lost position of Mid dev rule: %s", cb)
	}
}

func TestR227WPositiveChatLeadingSystemStillHoisted(t *testing.T) {
	body := []byte(`{"model":"gpt-5.1","messages":[
		{"role":"system","content":"S1"},
		{"role":"developer","content":"S2"},
		{"role":"user","content":"U1"},
		{"role":"assistant","content":"A1"}
	]}`)
	ic, _ := codec.Inbound(codec.ProtocolChatCompletions)
	req, err := ic.DecodeRequest(body)
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	sys := r227wJoinedBlocks(req.System)
	if !strings.Contains(sys, "S1") || !strings.Contains(sys, "S2") || strings.Contains(sys, "<system-reminder>") {
		t.Errorf("leading system blocks must stay verbatim in req.System: %q", sys)
	}
	if len(req.Messages) != 2 || req.Messages[0].Role != ir.RoleUser || req.Messages[1].Role != ir.RoleAssistant {
		t.Fatalf("unexpected messages: %+v", req.Messages)
	}
	oc, _ := codec.Outbound(codec.ProtocolChatCompletions)
	enc, err := oc.EncodeRequest(req)
	if err != nil || !strings.Contains(string(enc), `"role":"system"`) {
		t.Fatalf("chat encode leading system failed: %v %s", err, enc)
	}
}

func TestR227WPositiveResponsesLeadingAndRefusalGuardsPreserved(t *testing.T) {
	body := []byte(`{"model":"gpt-5.1","instructions":"Inst","input":[
		{"type":"message","role":"developer","content":[{"type":"input_text","text":"Lead dev"}]},
		{"type":"message","role":"user","content":[{"type":"input_text","text":"Hi"}]}
	]}`)
	ic, _ := codec.Inbound(codec.ProtocolResponses)
	req, err := ic.DecodeRequest(body)
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	sys := r227wJoinedBlocks(req.System)
	if !strings.Contains(sys, "Inst") || !strings.Contains(sys, "Lead dev") || len(req.Messages) != 1 {
		t.Fatalf("leading system changed: sys=%q msgs=%d", sys, len(req.Messages))
	}
	// refusal 混进 system 在段首和会话中段都必须继续拒绝（既有锁纪律）。
	badLead := []byte(`{"model":"gpt-5.1","input":[{"type":"message","role":"system","content":[{"type":"refusal","text":"no"}]}]}`)
	if _, err := ic.DecodeRequest(badLead); err == nil {
		t.Errorf("leading system with refusal must still be rejected")
	}
	badMid := []byte(`{"model":"gpt-5.1","input":[
		{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]},
		{"type":"message","role":"developer","content":[{"type":"refusal","text":"no"}]}
	]}`)
	if _, err := ic.DecodeRequest(badMid); err == nil {
		t.Errorf("mid-conversation developer with refusal must still be rejected")
	}
}
