// Placement: backend/codec/r512u3a_customtool_nonstream_test.go (package codec_test).
//
// 车道 A（IR→anthropic 响应编码注记完备性）：responses 上游的
// custom_tool_call 输出条目（自由文本入参）经 IR 投给 anthropic 客户端时，
// tool_use.input 对象槽位以 {"input":…} 投影承载——入参原文不丢、custom 形态
// 降级。流式编码器 Notes() 早已按 codec.CustomToolDowngradeNote 报出这一降级，
// 非流式 EncodeResponseLossy 此前零注记（规则 b 缺口）。本测试钉住补齐后的
// 非流式注记：与流式同判据（Kind==ToolCustom）、同措辞，wire 形状不变。
// 控制组：普通 function 调用不报；chat 非流式原生 custom 形态不降级不报。
package codec_test

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r512u3aCustomResponse(calls int) *ir.Response {
	resp := &ir.Response{
		ID: "resp_0e7a1b2c3d4f5a6b7c8d9e0f1a2b3c4d", Model: "gpt-5.2-2025-12-11",
		StopReason: ir.StopToolUse,
		Usage:      ir.Usage{InputTokens: 42, OutputTokens: 31},
	}
	texts := []string{
		"*** Begin Patch\n*** Update File: src/app.py\n@@\n-old line\n+new line\n*** End Patch",
		"*** Begin Patch\n*** Add File: b.md\n+hello \"world\"\n*** End Patch",
	}
	for i := 0; i < calls; i++ {
		txt := texts[i%len(texts)]
		resp.Content = append(resp.Content, ir.Block{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{
			ID:        []string{"call_CustomPatchWx9kLm2p", "call_CustomPatchQ7rTn4vX"}[i%2],
			Name:      "apply_patch",
			Kind:      ir.ToolCustom,
			InputText: txt,
			Input:     string(ir.MarshalCustomInput(txt)),
		}})
	}
	return resp
}

func r512u3aStreamNotes(t *testing.T, target string, resp *ir.Response) []string {
	t.Helper()
	ic, ok := codec.Inbound(target)
	if !ok {
		t.Fatalf("%s inbound missing", target)
	}
	enc := ic.NewStreamEncoder(nil)
	for _, ev := range ir.ResponseEvents(resp) {
		if _, err := enc.Encode(ev); err != nil {
			t.Fatalf("%s stream Encode(%s): %v", target, ev.Type, err)
		}
	}
	enc.Finish()
	if sn, ok := enc.(codec.StreamNotes); ok {
		return sn.Notes()
	}
	return nil
}

func r512u3aHasNote(notes []string, want string) bool {
	for _, n := range notes {
		if n == want {
			return true
		}
	}
	return false
}

// 核心断言：非流式 EncodeResponseLossy 必须报出 custom 降级注记（pre-fix FAIL：
// 零注记静默），且 wire 仍以 {"input":…} 投影承载自由文本（note-only，不改形状）。
func TestR512U3ANonStreamCustomToolDowngradeNoted(t *testing.T) {
	resp := r512u3aCustomResponse(1)
	ic, _ := codec.Inbound("anthropic")
	lre, ok := ic.(codec.LossyResponseEncoder)
	if !ok {
		t.Fatal("anthropic not LossyResponseEncoder")
	}
	body, notes, err := lre.EncodeResponseLossy(resp)
	if err != nil {
		t.Fatalf("EncodeResponseLossy: %v", err)
	}
	want := codec.CustomToolDowngradeNote(1)
	if !r512u3aHasNote(notes, want) {
		t.Fatalf("non-stream custom downgrade silent (rule b gap): notes=%v, want %q", notes, want)
	}
	s := string(body)
	if !strings.Contains(s, `"type":"tool_use"`) || !strings.Contains(s, `"name":"apply_patch"`) {
		t.Fatalf("wire lost tool_use shape: %s", s)
	}
	if !strings.Contains(s, `"input":{"input":`) {
		t.Fatalf("wire must carry the {\"input\":...} projection unchanged: %s", s)
	}
}

// 规则 b：同一 IR 响应，非流式与流式必须报出逐字一致的降级注记。
func TestR512U3ANonStreamStreamParity(t *testing.T) {
	resp := r512u3aCustomResponse(1)
	ic, _ := codec.Inbound("anthropic")
	_, notes, err := ic.(codec.LossyResponseEncoder).EncodeResponseLossy(resp)
	if err != nil {
		t.Fatalf("EncodeResponseLossy: %v", err)
	}
	sn := r512u3aStreamNotes(t, "anthropic", resp)
	want := codec.CustomToolDowngradeNote(1)
	if !r512u3aHasNote(notes, want) || !r512u3aHasNote(sn, want) {
		t.Fatalf("rule b parity broken: non-stream=%v stream=%v (both want %q)", notes, sn, want)
	}
}

// 多次 custom 调用按条数报出。
func TestR512U3AMultipleCustomCallsCounted(t *testing.T) {
	resp := r512u3aCustomResponse(2)
	ic, _ := codec.Inbound("anthropic")
	_, notes, err := ic.(codec.LossyResponseEncoder).EncodeResponseLossy(resp)
	if err != nil {
		t.Fatalf("EncodeResponseLossy: %v", err)
	}
	if !r512u3aHasNote(notes, codec.CustomToolDowngradeNote(2)) {
		t.Fatalf("want count 2 note: notes=%v", notes)
	}
}

// 控制组：普通 function 调用（JSON 参数）非流式/流式都不报 custom 降级。
func TestR512U3AControlFunctionToolSilent(t *testing.T) {
	resp := &ir.Response{
		ID: "resp_0fn1control", Model: "gpt-5.2-2025-12-11", StopReason: ir.StopToolUse,
		Content: []ir.Block{{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{
			ID: "call_FnCtrlWx9kLm2p", Name: "get_weather", Input: `{"city":"Paris"}`,
		}}},
	}
	ic, _ := codec.Inbound("anthropic")
	_, notes, err := ic.(codec.LossyResponseEncoder).EncodeResponseLossy(resp)
	if err != nil {
		t.Fatalf("EncodeResponseLossy: %v", err)
	}
	for _, n := range notes {
		if strings.Contains(n, "custom tool call(s)") {
			t.Fatalf("function tool falsely reported as custom downgrade: %v", notes)
		}
	}
	for _, n := range r512u3aStreamNotes(t, "anthropic", resp) {
		if strings.Contains(n, "custom tool call(s)") {
			t.Fatalf("stream function tool falsely reported: %v", notes)
		}
	}
}

// 控制组：chat 非流式有原生 custom 形态（type=custom），不降级、不报。
func TestR512U3AControlChatCustomPreserved(t *testing.T) {
	resp := r512u3aCustomResponse(1)
	ic, _ := codec.Inbound("chat_completions")
	body, notes, err := ic.(codec.LossyResponseEncoder).EncodeResponseLossy(resp)
	if err != nil {
		t.Fatalf("EncodeResponseLossy: %v", err)
	}
	if !strings.Contains(string(body), `"type":"custom"`) {
		t.Fatalf("chat non-stream must preserve native custom kind: %s", body)
	}
	for _, n := range notes {
		if strings.Contains(n, "custom tool call(s)") {
			t.Fatalf("chat native custom falsely reported as downgrade: %v", notes)
		}
	}
}
