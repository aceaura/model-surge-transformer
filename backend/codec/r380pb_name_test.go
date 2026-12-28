// Placement: backend/codec/r380pb_name_test.go
// package codec_test
//
// 车道 B（消息参与者 name 字段跨族）候选测试，波次 W42 / r380-w42。
//
// 缺陷：chat 会话开始前的 system/developer 消息携带的发送者名（messages[].name）
// 在上提为顶层系统提示（req.System 是块列表、无逐消息名字槽位）时被静默丢弃：
//   - 同族 chat→chat 往返丢掉系统消息的 name（ir.Message.Name 契约承诺「同族往返
//     原样带回」，官方 system/developer 消息确有 name 槽位）；
//   - 跨族时 countMessageNames 只数 req.Messages，上提的名字不在其中，丢损注记
//     漏数甚至整条不发（仅一条具名 developer 消息时跨族零注记）。
//
// 修复：新增 ir.Request.SystemName 单独收下上提的系统消息名，chat 出站回写、
// DescribeLossy 计入发送者名丢损。本测试只走公开 wire API（解码→编码→检视 JSON
// 与注记），不引用新增 IR 字段，故在干净生产态可编译并于运行时断言失败。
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

// r380pbDecode 走入口协议公开解码。
func r380pbDecode(t *testing.T, proto string, body string) *ir.Request {
	t.Helper()
	ic, ok := codec.Inbound(proto)
	if !ok {
		t.Fatalf("no inbound codec for %q", proto)
	}
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("decode %s: %v", proto, err)
	}
	return req
}

// r380pbEncode 走出站协议公开有损编码，返回请求体与注记。
func r380pbEncode(t *testing.T, proto string, req *ir.Request) (string, []string) {
	t.Helper()
	oc, ok := codec.Outbound(proto)
	if !ok {
		t.Fatalf("no outbound codec for %q", proto)
	}
	le, ok := oc.(codec.LossyEncoder)
	if !ok {
		t.Fatalf("outbound %q must implement LossyEncoder", proto)
	}
	body, notes, err := le.EncodeRequestLossy(req.Clone())
	if err != nil {
		t.Fatalf("encode %s: %v", proto, err)
	}
	return string(body), notes
}

// r380pbWireMsg 是 chat 出站消息的最小检视形状（只取 role/name）。
type r380pbWireMsg struct {
	Role string `json:"role"`
	Name string `json:"name"`
}

// r380pbChatMsgs 解出 chat 出站体的消息列表。
func r380pbChatMsgs(t *testing.T, body string) []r380pbWireMsg {
	t.Helper()
	var w struct {
		Messages []r380pbWireMsg `json:"messages"`
	}
	if err := json.Unmarshal([]byte(body), &w); err != nil {
		t.Fatalf("unmarshal chat body: %v\n%s", err, body)
	}
	return w.Messages
}

// r380pbSenderNote 返回发送者名丢损注记（含 "sender name" 的那条），没有则空串。
func r380pbSenderNote(notes []string) string {
	for _, n := range notes {
		if strings.Contains(n, "sender name") {
			return n
		}
	}
	return ""
}

// TestR380PBSystemNameRoundTrip：具名前置 system/developer 消息同族 chat→chat
// 往返必须原样带回 name。修复前上提丢名，系统消息 name 为空 → 运行时失败。
func TestR380PBSystemNameRoundTrip(t *testing.T) {
	cases := []struct {
		role string
		name string
	}{
		{"system", "orchestrator"},
		{"developer", "devops"},
	}
	for _, c := range cases {
		t.Run(c.role, func(t *testing.T) {
			body := `{"model":"m","max_tokens":256,"messages":[{"role":"` + c.role +
				`","name":"` + c.name + `","content":"rules"},{"role":"user","content":"hi"}]}`
			req := r380pbDecode(t, codec.ProtocolChatCompletions, body)
			out, _ := r380pbEncode(t, codec.ProtocolChatCompletions, req)
			msgs := r380pbChatMsgs(t, out)
			if len(msgs) == 0 {
				t.Fatalf("no messages in chat output: %s", out)
			}
			if msgs[0].Role != "system" {
				t.Fatalf("first message role = %q, want system: %s", msgs[0].Role, out)
			}
			if msgs[0].Name != c.name {
				t.Errorf("同族往返系统消息发送者名丢失: got name=%q, want %q\n%s",
					msgs[0].Name, c.name, out)
			}
		})
	}
}

// TestR380PBDeveloperNameCrossFamilyNote：仅一条具名 developer 消息跨族时，
// 发送者名丢损必须报注记。修复前上提丢名且 countMessageNames 漏数 → 零注记 → 失败。
func TestR380PBDeveloperNameCrossFamilyNote(t *testing.T) {
	body := `{"model":"m","max_tokens":256,"messages":[{"role":"developer","name":"devops","content":"rules"},{"role":"user","content":"hi"}]}`
	req := r380pbDecode(t, codec.ProtocolChatCompletions, body)
	for _, out := range []string{codec.ProtocolAnthropic, codec.ProtocolResponses, codec.ProtocolGemini} {
		t.Run(out, func(t *testing.T) {
			_, notes := r380pbEncode(t, out, req)
			note := r380pbSenderNote(notes)
			if note == "" {
				t.Fatalf("%s 丢弃了具名 developer 消息的发送者名却零注记（静默丢）: %v", out, notes)
			}
			if !strings.Contains(note, "1 message(s)") {
				t.Errorf("%s 发送者名丢损注记计数错误（应恰 1 条）: %q", out, note)
			}
		})
	}
}

// TestR380PBSystemNameCountAccuracy：具名 system + user + assistant 三条跨族，
// 发送者名丢损注记必须计 3。修复前上提的系统名漏数 → 报 2 → 失败。
func TestR380PBSystemNameCountAccuracy(t *testing.T) {
	body := `{"model":"m","max_tokens":256,"messages":[{"role":"system","name":"orchestrator","content":"You are helpful."},{"role":"user","name":"alice","content":"hi"},{"role":"assistant","name":"bot","content":"hello"}]}`
	req := r380pbDecode(t, codec.ProtocolChatCompletions, body)
	_, notes := r380pbEncode(t, codec.ProtocolAnthropic, req)
	note := r380pbSenderNote(notes)
	if note == "" {
		t.Fatalf("跨族丢弃三条发送者名却零注记: %v", notes)
	}
	if !strings.Contains(note, "3 message(s)") {
		t.Errorf("发送者名丢损注记应计 3 条（含上提的系统消息名）: %q", note)
	}
}

// TestR380PBUserNameControl 是对照组：具名 user 消息（非上提系统消息）的同族
// 往返与跨族注记本就正确，修复前后都必须 PASS，证明失败仅源于上提系统名一路。
func TestR380PBUserNameControl(t *testing.T) {
	body := `{"model":"m","max_tokens":256,"messages":[{"role":"user","name":"alice","content":"hi"}]}`
	req := r380pbDecode(t, codec.ProtocolChatCompletions, body)
	out, _ := r380pbEncode(t, codec.ProtocolChatCompletions, req)
	msgs := r380pbChatMsgs(t, out)
	if len(msgs) == 0 || msgs[0].Name != "alice" {
		t.Fatalf("对照组：具名 user 消息同族往返应保留 name: %s", out)
	}
	_, notes := r380pbEncode(t, codec.ProtocolAnthropic, req)
	note := r380pbSenderNote(notes)
	if note == "" || !strings.Contains(note, "1 message(s)") {
		t.Fatalf("对照组：具名 user 消息跨族应报 1 条发送者名丢损: %v", notes)
	}
}
