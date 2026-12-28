// Placement: backend/codec/r410zb_customtooldecl_note_test.go
// package codec_test
//
// chat_completions 入站 tools[].type=="custom" 的官方声明形态是嵌套
// {"type":"custom","custom":{"name":…,"description":…,"format":…}}（官方
// openai ChatCompletionCustomToolParam：name 在 custom.name，不在 function.name）。
// 不支持的工具类型按既有治理整条跳过并出一条 skipped tool 注记——但注记此前
// 只读 function.name，官方 custom 形态的 function 槽为空，注记恒成
// skipped tool ""：被丢声明的身份在唯一的交代通道里静默丢失，多件 custom
// 工具的注记彼此无法区分。responses 兄弟的扁平 custom 声明（name 在顶层）
// 注记点名正确，chat 官方嵌套形态与之不对称。本测试钉住注记必须点出
// custom.name，且既有 function.name 优先的混合写法与正常函数工具不受影响。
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

func r410zbDecodeReq(t *testing.T, body string) *ir.Request {
	t.Helper()
	ic, ok := codec.Inbound(codec.ProtocolChatCompletions)
	if !ok {
		t.Fatalf("inbound %q not registered", codec.ProtocolChatCompletions)
	}
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	return req
}

func r410zbHasNote(notes []string, substr string) bool {
	for _, n := range notes {
		if strings.Contains(n, substr) {
			return true
		}
	}
	return false
}

// 核心：官方嵌套 custom 声明（grammar format）被跳过时，注记必须点出
// custom.name，而不是空名。可承载的函数工具照常留下，custom 声明不进 IR。
func TestR410ZBCustomToolDeclNoteNamesTool(t *testing.T) {
	body := `{"model":"m","messages":[{"role":"user","content":"hi"}],"tools":[` +
		`{"type":"custom","custom":{"name":"grep","description":"search text",` +
		`"format":{"type":"grammar","grammar":{"syntax":"lark","definition":"start: WORD"}}}},` +
		`{"type":"function","function":{"name":"alpha","parameters":{"type":"object"}}}]}`
	req := r410zbDecodeReq(t, body)
	notes := ir.Sanitize(req)
	if !r410zbHasNote(notes, `skipped tool "grep": unsupported type "custom"`) {
		t.Errorf("官方 custom 声明的跳过注记没点出 custom.name=grep: %v", notes)
	}
	if r410zbHasNote(notes, `skipped tool "": unsupported type "custom"`) {
		t.Errorf("注记仍是空名，被丢声明身份丢失: %v", notes)
	}
	if len(req.Tools) != 1 || req.Tools[0].Name != "alpha" {
		t.Errorf("工具集合 = %+v，想要仅剩函数工具 alpha", req.Tools)
	}
}

// 多件不同的官方 custom 声明：注记必须各自点名，彼此可区分（空名会让
// 两条注记完全相同，客户端无从映射到具体声明）。
func TestR410ZBCustomToolDeclNoteDistinguishesMultiple(t *testing.T) {
	body := `{"model":"m","messages":[{"role":"user","content":"hi"}],"tools":[` +
		`{"type":"custom","custom":{"name":"grep","format":{"type":"text"}}},` +
		`{"type":"custom","custom":{"name":"sed","format":{"type":"text"}}}]}`
	req := r410zbDecodeReq(t, body)
	notes := ir.Sanitize(req)
	if !r410zbHasNote(notes, `skipped tool "grep": unsupported type "custom"`) {
		t.Errorf("第一件 custom 声明注记没点名 grep: %v", notes)
	}
	if !r410zbHasNote(notes, `skipped tool "sed": unsupported type "custom"`) {
		t.Errorf("第二件 custom 声明注记没点名 sed: %v", notes)
	}
	if len(req.Tools) != 0 {
		t.Errorf("custom 声明不应进 IR 工具集合: %+v", req.Tools)
	}
}

// text format（无约束自由文本）的官方 custom 声明同样点名。
func TestR410ZBCustomToolDeclTextFormatNoteNamesTool(t *testing.T) {
	body := `{"model":"m","messages":[{"role":"user","content":"hi"}],"tools":[` +
		`{"type":"custom","custom":{"name":"freeform","format":{"type":"text"}}}]}`
	req := r410zbDecodeReq(t, body)
	notes := ir.Sanitize(req)
	if !r410zbHasNote(notes, `skipped tool "freeform": unsupported type "custom"`) {
		t.Errorf("text format custom 声明注记没点名 freeform: %v", notes)
	}
}

// 控制组：type 与 function 槽并给的混合写法（既有 toolintent 锁定的形态），
// function.name 非空时优先用它点名——pre/post 均通过，修复不得改动它。
func TestR410ZBHybridFunctionNameNoteUnchanged(t *testing.T) {
	body := `{"model":"m","messages":[{"role":"user","content":"hi"}],"tools":[` +
		`{"type":"custom","function":{"name":"cs"}},{"type":"function","function":{"name":"alpha"}}]}`
	req := r410zbDecodeReq(t, body)
	notes := ir.Sanitize(req)
	if !r410zbHasNote(notes, `skipped tool "cs": unsupported type "custom"`) {
		t.Errorf("混合写法注记应优先 function.name=cs: %v", notes)
	}
	if len(req.Tools) != 1 || req.Tools[0].Name != "alpha" {
		t.Errorf("工具集合 = %+v，想要仅剩 alpha", req.Tools)
	}
}

// 控制组：正常函数工具与省略 type 的写法不出任何注记（修复不得让注记泛滥）。
func TestR410ZBFunctionAndOmittedTypeNoNote(t *testing.T) {
	for _, body := range []string{
		`{"model":"m","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function","function":{"name":"alpha"}}]}`,
		`{"model":"m","messages":[{"role":"user","content":"hi"}],"tools":[{"function":{"name":"beta"}}]}`,
	} {
		req := r410zbDecodeReq(t, body)
		if len(req.DecodeNotes) != 0 {
			t.Errorf("正常函数工具形态不应产生注记: %v", req.DecodeNotes)
		}
		if notes := ir.Sanitize(req); len(notes) != 0 {
			t.Errorf("正常函数工具形态 Sanitize 应返回 nil: %v", notes)
		}
	}
}

// 注记升级到结构化诊断后，Reason 仍须点出被丢的 custom 工具名（诊断是
// 客户端唯一能看到的交代，空名会让这条 loss 诊断指不出具体声明）。
func TestR410ZBCustomToolDeclNoteReachesDiagnostics(t *testing.T) {
	body := `{"model":"m","messages":[{"role":"user","content":"hi"}],"tools":[` +
		`{"type":"custom","custom":{"name":"grep","format":{"type":"text"}}}]}`
	req := r410zbDecodeReq(t, body)
	notes := ir.Sanitize(req)
	diags := codec.DiagnosticsFromNotes(notes, codec.ProtocolChatCompletions, "", codec.StageDecodeRequest)
	var hit bool
	for _, d := range diags {
		if strings.Contains(d.Reason, `skipped tool "grep": unsupported type "custom"`) {
			hit = true
		}
	}
	if !hit {
		t.Errorf("结构化诊断 Reason 没点出 custom.name=grep: %+v", diags)
	}
}
