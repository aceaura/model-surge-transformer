package codec_test

// Placement: backend/codec/gemini_part_aux_keys_test.go
// Package: codec_test
//
// gemini 响应侧 Part 是「哪个字段非空」的判别式联合体。官方 google-genai types.Part
// 在数据 oneof（text/inlineData/functionCall...）之外还可并列携带附属元数据键：
// speechMetadata（说话人/风格，官方文档「May be set alongside text」）、partMetadata
// （agent 元数据）、audioTranscription（音频转写）、toolCall/toolResponse 等。
//
// 纯未知 part（无任何已知内容，如 executableCode）早已由 DroppedUnknownPartsNote 报出；
// 纯媒体 part（仅 inlineData/fileData）由 droppedResponseMediaNote 报出。但「已知内容
// 会被转发 + 未建模附属键」的混合 part（text+speechMetadata、text+partMetadata、
// functionCall+partMetadata）：已知内容照常解码转发，附属键却无 IR 槽位被静默丢弃、
// 零注记——客户端分不出「模型没附这些元数据」与「附了被我们丢了」。
//
// 以下钉住 note-only 加性修复：混合 part 的附属键经独立构造器 DroppedPartAuxiliaryKeysNote
// 报出（流式按 part 序号+键集跨帧去重，非流式同判据规则 b），已知内容照常转发不受影响，
// null 值空壳不算真载荷（规则 a），纯未知 part 仍走既有 unmodeled 注记、纯媒体 part 仍走
// 既有 media 注记（不重复报），措辞刻意不含 "unmodeled"（既有
// TestKnownPartWithExtraKeyNotFlagged 钉住已知内容 part 不被报成整 part 未建模丢弃）。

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

const (
	r491n3cAuxSub     = "auxiliary part metadata key(s)"
	r491n3cThreeParts = "from 3 response part(s)"
	r491n3cOnePart    = "from 1 response part(s)"
	r491n3cMixedBody  = `{"candidates":[{"index":0,"content":{"role":"model","parts":[` +
		`{"text":"Hello from Alice.","speechMetadata":{"speaker":"Alice","style":"excited"}},` +
		`{"text":"See the attached report.","partMetadata":{"source_file":"report-q3.pdf","stream_id":"mux-7"}},` +
		`{"functionCall":{"id":"call_Zt4mN8rV2","name":"lookup","args":{"q":"paris"}},"partMetadata":{"origin":"agent"}}` +
		`]},"finishReason":"STOP"}],` +
		`"usageMetadata":{"promptTokenCount":6,"candidatesTokenCount":9,"totalTokenCount":15},` +
		`"modelVersion":"gemini-2.5-flash-preview-tts","responseId":"resp_Kd7wR3nX5"}`
	r491n3cMixedSnakeBody = `{"candidates":[{"index":0,"content":{"role":"model","parts":[` +
		`{"text":"Hello from Alice.","speech_metadata":{"speaker":"Alice","style":"excited"}},` +
		`{"text":"See the attached report.","part_metadata":{"source_file":"report-q3.pdf","stream_id":"mux-7"}},` +
		`{"function_call":{"id":"call_Zt4mN8rV2","name":"lookup","args":{"q":"paris"}},"part_metadata":{"origin":"agent"}}` +
		`]},"finish_reason":"STOP"}],` +
		`"usage_metadata":{"prompt_token_count":6,"candidates_token_count":9,"total_token_count":15},` +
		`"model_version":"gemini-2.5-flash-preview-tts","response_id":"resp_Kd7wR3nX5"}`
)

func r491n3cHasNote(notes []string, sub string) bool {
	for _, n := range notes {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

func r491n3cNonStream(t *testing.T, body string) (*ir.Response, []string) {
	t.Helper()
	oc, ok := codec.Outbound("gemini")
	if !ok {
		t.Fatal("gemini outbound missing")
	}
	ld, ok := oc.(codec.LossyResponseDecoder)
	if !ok {
		t.Fatal("gemini outbound does not implement LossyResponseDecoder")
	}
	resp, notes, err := ld.DecodeResponseLossy([]byte(body))
	if err != nil {
		t.Fatalf("gemini DecodeResponseLossy: %v", err)
	}
	return resp, notes
}

func r491n3cStreamNotes(t *testing.T, frames ...string) []string {
	t.Helper()
	oc, ok := codec.Outbound("gemini")
	if !ok {
		t.Fatal("gemini outbound missing")
	}
	dec := oc.NewStreamDecoder()
	for _, f := range frames {
		if _, err := dec.Feed("", f); err != nil {
			t.Fatalf("gemini stream Feed: %v", err)
		}
	}
	dec.Finish()
	if sn, ok := dec.(interface{ Notes() []string }); ok {
		return sn.Notes()
	}
	t.Fatal("gemini stream decoder does not expose Notes()")
	return nil
}

// r491n3cAssertAuxNote 钉住附属键注记报出、含 kinds、且措辞不含 "unmodeled"。
func r491n3cAssertAuxNote(t *testing.T, notes []string, countSub string, kinds ...string) {
	t.Helper()
	if !r491n3cHasNote(notes, r491n3cAuxSub) {
		t.Fatalf("混合 part 附属键静默丢失（无 auxiliary 注记）：%v", notes)
	}
	if !r491n3cHasNote(notes, countSub) {
		t.Fatalf("附属键注记 part 计数不符（期望 %q）：%v", countSub, notes)
	}
	for _, k := range kinds {
		if !r491n3cHasNote(notes, k) {
			t.Fatalf("附属键注记缺键名 %q：%v", k, notes)
		}
	}
	if r491n3cHasNote(notes, "unmodeled") {
		t.Fatalf("附属键注记措辞误含 unmodeled（会破坏既有已知内容 part 锁）：%v", notes)
	}
}

// 非流式：text+speechMetadata / text+partMetadata / functionCall+partMetadata 三混合 part
// 报附属键注记（3 part），已知内容照常转发。
func TestR491N3CMixedPartAuxKeysNonStream(t *testing.T) {
	resp, notes := r491n3cNonStream(t, r491n3cMixedBody)
	r491n3cAssertAuxNote(t, notes, r491n3cThreeParts, "partMetadata", "speechMetadata")
	// 已知内容转发不受影响：两段正文 + 一个工具调用。
	var texts []string
	toolSeen := false
	for _, b := range resp.Content {
		if b.Type == ir.BlockText {
			texts = append(texts, b.Text)
		}
		if b.Type == ir.BlockToolUse && b.ToolUse != nil && b.ToolUse.Name == "lookup" {
			toolSeen = true
		}
	}
	if len(texts) != 2 || texts[0] != "Hello from Alice." || texts[1] != "See the attached report." {
		t.Fatalf("已知正文转发被破坏：%+v", texts)
	}
	if !toolSeen {
		t.Fatalf("已知 functionCall 转发被破坏：%+v", resp.Content)
	}
}

// 流式：同判据同报（规则 b），单帧三混合 part 计 3。
func TestR491N3CMixedPartAuxKeysStream(t *testing.T) {
	notes := r491n3cStreamNotes(t, r491n3cMixedBody)
	r491n3cAssertAuxNote(t, notes, r491n3cThreeParts, "partMetadata", "speechMetadata")
}

// 蛇形形态：speech_metadata/part_metadata 键名原样报出（键名双名兼容）。
func TestR491N3CSnakeAuxKeysNonStream(t *testing.T) {
	_, notes := r491n3cNonStream(t, r491n3cMixedSnakeBody)
	r491n3cAssertAuxNote(t, notes, r491n3cThreeParts, "part_metadata", "speech_metadata")
}

// 规则 a：null 值附属键是空壳（protojson null=未设），不算真载荷、不报注记。
func TestR491N3CNullAuxKeySilent(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[` +
		`{"text":"Hello.","speechMetadata":null,"partMetadata":null}` +
		`]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2}}`
	_, notes := r491n3cNonStream(t, body)
	if r491n3cHasNote(notes, r491n3cAuxSub) {
		t.Fatalf("null 空壳附属键误报注记：%v", notes)
	}
}

// 加性对照：纯未知 part（executableCode）仍走既有 unmodeled 注记，不被附属键注记取代。
func TestR491N3CPureUnknownPartStillUnmodeledNote(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[` +
		`{"executableCode":{"language":"PYTHON","code":"print(1)"}}` +
		`]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2}}`
	_, notes := r491n3cNonStream(t, body)
	if !r491n3cHasNote(notes, "unmodeled") {
		t.Fatalf("纯未知 part 既有 unmodeled 注记丢失：%v", notes)
	}
	if r491n3cHasNote(notes, r491n3cAuxSub) {
		t.Fatalf("纯未知 part 误报附属键注记（应走 unmodeled）：%v", notes)
	}
}

// 加性对照：纯媒体 part（inlineData+audioTranscription）仍走既有 media 注记，不重复报附属键。
func TestR491N3CPureMediaPartNotDoubleNoted(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[` +
		`{"inlineData":{"mimeType":"audio/wav","data":"UklGRg=="},"audioTranscription":{"text":"hi"}}` +
		`]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2}}`
	_, notes := r491n3cNonStream(t, body)
	if !r491n3cHasNote(notes, "dropped a audio/wav part") {
		t.Fatalf("纯媒体 part 既有 media 注记丢失：%v", notes)
	}
	if r491n3cHasNote(notes, r491n3cAuxSub) {
		t.Fatalf("纯媒体 part 重复报附属键注记（已由 media 注记覆盖）：%v", notes)
	}
}

// 加性对照：仅已知内容、无附属键的 part 不报附属键注记。
func TestR491N3CKnownPartNoAuxKeyClean(t *testing.T) {
	body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[` +
		`{"text":"Plain text."}` +
		`]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2}}`
	_, notes := r491n3cNonStream(t, body)
	if r491n3cHasNote(notes, r491n3cAuxSub) {
		t.Fatalf("无附属键的纯已知内容 part 误报注记：%v", notes)
	}
}

// 流式跨帧去重：同一混合 part 帧重发两次，按 part 序号+键集去重仍计 1 part。
func TestR491N3CStreamCrossFrameDedup(t *testing.T) {
	frame := `{"candidates":[{"index":0,"content":{"role":"model","parts":[` +
		`{"text":"Hello from Alice.","speechMetadata":{"speaker":"Alice"}}` +
		`]},"finishReason":"STOP"}],"usageMetadata":{"candidatesTokenCount":2}}`
	notes := r491n3cStreamNotes(t, frame, frame)
	r491n3cAssertAuxNote(t, notes, r491n3cOnePart, "speechMetadata")
}
