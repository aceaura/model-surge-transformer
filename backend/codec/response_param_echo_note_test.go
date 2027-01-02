package codec_test

// Placement: backend/codec/response_param_echo_note_test.go
// Package: codec_test
//
// responses 响应对象对请求旋钮的回显——官方 response.tool_choice /
// parallel_tool_calls / text（format/verbosity）/ truncation——在 wireResponse
// 上没有槽位，json.Unmarshal 静默吞掉，流式 Notes() 与非流式
// DecodeResponseLossy 都无任何注记；且本族出站必填补齐无条件写
// tool_choice:"auto" / parallel_tool_calls:true，text/truncation 整体缺席——
// 非默认回显被静默改写成协议默认（parallel_tool_calls:false→true 是语义反转）。
// 与请求侧 paramfidelity（报「目标协议表达不了请求参数」）是不同维度：这里钉的是
// 上游响应回显在解码时的丢失。以下钉住：流式与非流式同损同报（规则 b）、
// 单流多帧去重不虚报、只计非默认回显（默认回显是 ubiquitous 结构回声，
// 缺席/显式 null/空壳 text:{} 不误报）、四个旋钮各自独立触发、
// 正文与用量采集不受影响、出站字节不变（加性）。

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

const r482k3bNoteSub = "dropped the request-parameter echo"

const r482k3bMsgItem = `{"type":"message","id":"msg_Wx9kLm2pQ7","status":"completed","role":"assistant","content":[{"type":"output_text","text":"The weather is sunny.","annotations":[]}]}`

// 四个旋钮全部偏离默认：指名函数选择、禁并行、json_schema 格式 + low 详略度、auto 截断。
const r482k3bEchoAll = `,"tool_choice":{"type":"function","name":"get_weather"},"parallel_tool_calls":false,"text":{"format":{"type":"json_schema","name":"weather_report","schema":{"type":"object"},"strict":true},"verbosity":"low"},"truncation":"auto"`

// 纯默认回显：每份正常响应都带的 ubiquitous 结构回声，不得触发注记。
const r482k3bEchoDefault = `,"tool_choice":"auto","parallel_tool_calls":true,"text":{"format":{"type":"text"},"verbosity":"medium"},"truncation":"disabled"`

func r482k3bHasNote(notes []string, sub string) bool {
	for _, n := range notes {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

func r482k3bCountNote(notes []string, sub string) int {
	n := 0
	for _, note := range notes {
		if strings.Contains(note, sub) {
			n++
		}
	}
	return n
}

func r482k3bRespObj(status, output, echoes string) string {
	return `{"id":"resp_Wx9kLm2pQ7","object":"response","created_at":1767000000,"model":"gpt-5","status":"` + status +
		`","output":[` + output + `],"tools":[],"usage":{"input_tokens":20,"output_tokens":9,"total_tokens":29}` + echoes + `}`
}

func r482k3bFrame(typ, status, output, echoes string) string {
	return `{"type":"` + typ + `","sequence_number":0,"response":` + r482k3bRespObj(status, output, echoes) + `}`
}

func r482k3bNonStream(t *testing.T, body string) (*ir.Response, []string) {
	t.Helper()
	oc, ok := codec.Outbound("responses")
	if !ok {
		t.Fatal("responses outbound missing")
	}
	ld, ok := oc.(codec.LossyResponseDecoder)
	if !ok {
		t.Fatal("responses outbound does not implement LossyResponseDecoder")
	}
	resp, notes, err := ld.DecodeResponseLossy([]byte(body))
	if err != nil {
		t.Fatalf("responses DecodeResponseLossy: %v", err)
	}
	return resp, notes
}

func r482k3bStreamNotes(t *testing.T, frames []string) []string {
	t.Helper()
	oc, ok := codec.Outbound("responses")
	if !ok {
		t.Fatal("responses outbound missing")
	}
	dec := oc.NewStreamDecoder()
	for _, f := range frames {
		if _, err := dec.Feed("", f); err != nil {
			t.Fatalf("responses stream Feed: %v", err)
		}
	}
	dec.Finish()
	if sn, ok := dec.(interface{ Notes() []string }); ok {
		return sn.Notes()
	}
	t.Fatal("responses stream decoder does not expose Notes()")
	return nil
}

// 非流式：四个非默认回显都要触发丢弃注记，注记点名四个旋钮，正文与用量照常采集。
func TestR482K3BNonStreamEchoNote(t *testing.T) {
	resp, notes := r482k3bNonStream(t, r482k3bRespObj("completed", r482k3bMsgItem, r482k3bEchoAll))
	if !r482k3bHasNote(notes, r482k3bNoteSub) {
		t.Fatalf("请求旋钮回显静默丢弃无注记：%v", notes)
	}
	for _, key := range []string{"tool_choice", "parallel_tool_calls", "text", "truncation"} {
		if !r482k3bHasNote(notes, key) {
			t.Errorf("注记没点名 %s：%v", key, notes)
		}
	}
	if len(resp.Content) != 1 || resp.Content[0].Text != "The weather is sunny." {
		t.Errorf("正文采集被破坏：%+v", resp.Content)
	}
	if resp.Usage.InputTokens != 20 || resp.Usage.OutputTokens != 9 {
		t.Errorf("用量采集被破坏：%+v", resp.Usage)
	}
}

// 流式：created + completed 都携带非默认回显 → Notes() 报出。
func TestR482K3BStreamEchoNote(t *testing.T) {
	frames := []string{
		r482k3bFrame("response.created", "in_progress", "", r482k3bEchoAll),
		r482k3bFrame("response.completed", "completed", r482k3bMsgItem, r482k3bEchoAll),
	}
	notes := r482k3bStreamNotes(t, frames)
	if !r482k3bHasNote(notes, r482k3bNoteSub) {
		t.Fatalf("流式请求旋钮回显静默丢弃无注记：%v", notes)
	}
}

// 流式跨帧去重：created/in_progress/completed 三帧重复携带全量回显，单流即单响应，只计一路。
func TestR482K3BStreamDedup(t *testing.T) {
	frames := []string{
		r482k3bFrame("response.created", "in_progress", "", r482k3bEchoAll),
		r482k3bFrame("response.in_progress", "in_progress", "", r482k3bEchoAll),
		r482k3bFrame("response.completed", "completed", r482k3bMsgItem, r482k3bEchoAll),
	}
	notes := r482k3bStreamNotes(t, frames)
	if n := r482k3bCountNote(notes, r482k3bNoteSub); n != 1 {
		t.Fatalf("跨帧去重失效：want 1 echo note, got %d：%v", n, notes)
	}
}

// 流式/非流式同损同报（规则 b）：两条路径的注记措辞逐字相同。
func TestR482K3BStreamNonStreamParity(t *testing.T) {
	_, nsNotes := r482k3bNonStream(t, r482k3bRespObj("completed", r482k3bMsgItem, r482k3bEchoAll))
	stNotes := r482k3bStreamNotes(t, []string{
		r482k3bFrame("response.created", "in_progress", "", r482k3bEchoAll),
		r482k3bFrame("response.completed", "completed", r482k3bMsgItem, r482k3bEchoAll),
	})
	var ns, st string
	for _, n := range nsNotes {
		if strings.Contains(n, r482k3bNoteSub) {
			ns = n
		}
	}
	for _, n := range stNotes {
		if strings.Contains(n, r482k3bNoteSub) {
			st = n
		}
	}
	if ns == "" || st == "" {
		t.Fatalf("两条路径都要报出：nonstream=%q stream=%q", ns, st)
	}
	if ns != st {
		t.Errorf("同损不同报：\nnonstream=%s\nstream   =%s", ns, st)
	}
}

// 回显只在部分帧出现也要报：created 默认 + completed 非默认（complete 钩子），
// created 非默认 + completed 默认（start 钩子）。
func TestR482K3BStreamPartialFrameEcho(t *testing.T) {
	late := r482k3bStreamNotes(t, []string{
		r482k3bFrame("response.created", "in_progress", "", r482k3bEchoDefault),
		r482k3bFrame("response.completed", "completed", r482k3bMsgItem, r482k3bEchoAll),
	})
	if !r482k3bHasNote(late, r482k3bNoteSub) {
		t.Errorf("仅终态帧带非默认回显漏报：%v", late)
	}
	early := r482k3bStreamNotes(t, []string{
		r482k3bFrame("response.created", "in_progress", "", r482k3bEchoAll),
		r482k3bFrame("response.completed", "completed", r482k3bMsgItem, r482k3bEchoDefault),
	})
	if !r482k3bHasNote(early, r482k3bNoteSub) {
		t.Errorf("仅开启帧带非默认回显漏报：%v", early)
	}
}

// 默认回显是 ubiquitous 结构回声：出站照实补齐无丢失，两条路径都不得误报。
func TestR482K3BDefaultEchoSilent(t *testing.T) {
	_, nsNotes := r482k3bNonStream(t, r482k3bRespObj("completed", r482k3bMsgItem, r482k3bEchoDefault))
	if r482k3bHasNote(nsNotes, r482k3bNoteSub) {
		t.Errorf("默认回显误报（非流式）：%v", nsNotes)
	}
	stNotes := r482k3bStreamNotes(t, []string{
		r482k3bFrame("response.created", "in_progress", "", r482k3bEchoDefault),
		r482k3bFrame("response.completed", "completed", r482k3bMsgItem, r482k3bEchoDefault),
	})
	if r482k3bHasNote(stNotes, r482k3bNoteSub) {
		t.Errorf("默认回显误报（流式）：%v", stNotes)
	}
}

// 缺席/显式 null/空壳 text:{} 都不算载荷，不得误报。
func TestR482K3BAbsentNullShellSilent(t *testing.T) {
	cases := []struct{ name, echoes string }{
		{"absent", ""},
		{"explicit_null", `,"tool_choice":null,"parallel_tool_calls":null,"text":null,"truncation":null`},
		{"text_empty_shell", `,"text":{}`},
		{"text_default_shell", `,"text":{"format":{"type":"text"},"verbosity":"medium"}`},
		{"format_empty_shell", `,"text":{"format":{}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, notes := r482k3bNonStream(t, r482k3bRespObj("completed", r482k3bMsgItem, tc.echoes))
			if r482k3bHasNote(notes, r482k3bNoteSub) {
				t.Errorf("%s 误报：%v", tc.name, notes)
			}
		})
	}
}

// 四个旋钮各自独立触发：只带一个非默认回显也要报（分账不漏）。
func TestR482K3BEachFieldIndependently(t *testing.T) {
	cases := []struct{ name, echoes string }{
		{"tool_choice_none", `,"tool_choice":"none"`},
		{"tool_choice_required", `,"tool_choice":"required"`},
		{"tool_choice_function", `,"tool_choice":{"type":"function","name":"get_weather"}`},
		{"parallel_false", `,"parallel_tool_calls":false`},
		{"verbosity_low", `,"text":{"verbosity":"low"}`},
		{"verbosity_high", `,"text":{"verbosity":"high"}`},
		{"format_json_schema", `,"text":{"format":{"type":"json_schema","name":"weather_report","schema":{"type":"object"}}}`},
		{"format_json_object", `,"text":{"format":{"type":"json_object"}}`},
		{"truncation_auto", `,"truncation":"auto"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, notes := r482k3bNonStream(t, r482k3bRespObj("completed", r482k3bMsgItem, tc.echoes))
			if !r482k3bHasNote(notes, r482k3bNoteSub) {
				t.Errorf("%s 非默认回显漏报：%v", tc.name, notes)
			}
		})
	}
}

// 加性证明：解码带非默认回显的响应后，出站字节仍走必填补齐的协议默认
// （tool_choice:"auto" / parallel_tool_calls:true），text/truncation 仍缺席——
// 本补丁只加注记，不改出站形状；正文与用量原样。
func TestR482K3BOutboundBytesUnchanged(t *testing.T) {
	resp, notes := r482k3bNonStream(t, r482k3bRespObj("completed", r482k3bMsgItem, r482k3bEchoAll))
	if !r482k3bHasNote(notes, r482k3bNoteSub) {
		t.Fatalf("前置：回显注记缺失：%v", notes)
	}
	ic, ok := codec.Inbound("responses")
	if !ok {
		t.Fatal("responses inbound missing")
	}
	out, err := ic.EncodeResponse(resp)
	if err != nil {
		t.Fatalf("EncodeResponse: %v", err)
	}
	s := string(out)
	for _, want := range []string{`"tool_choice":"auto"`, `"parallel_tool_calls":true`} {
		if !strings.Contains(s, want) {
			t.Errorf("出站必填补齐形状被改变：缺 %s：%s", want, s)
		}
	}
	for _, unwanted := range []string{`"truncation"`, `"verbosity"`, `"json_schema"`} {
		if strings.Contains(s, unwanted) {
			t.Errorf("出站凭空多出了回显键 %s：%s", unwanted, s)
		}
	}
	if !strings.Contains(s, "The weather is sunny.") {
		t.Errorf("出站正文丢失：%s", s)
	}
}
