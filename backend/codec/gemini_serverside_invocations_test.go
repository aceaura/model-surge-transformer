package codec_test

// Placement: backend/codec/gemini_serverside_invocations_test.go
// Package: codec_test
//
// gemini 请求 toolConfig.includeServerSideToolInvocations（官方 google-genai
// types.ToolConfig.include_server_side_tool_invocations，bool）入站丢弃注记如实性。
// 该键置 true 时要求上游把服务端工具调用（如 Google Search grounding）连同其响应
// 一并回进 Content 供客户端观察（types.py:6812-6815）。IR 没有这一「服务端工具
// 调用可见性」维度，跨族转发必然落空，同族 gemini 出站也不承载（encodeToolConfig
// 只重建 functionCallingConfig）。修复前该键后端-wide 未建模、入站静默吞掉、零注记
// ——上游真给了、IR 无槽、无任何报出，属 silent-drop。与 retrievalConfig/safetySettings
// 同纪律：收下、不转发、报一条可去重注记。
//
// 官方 SDK 线上双名（protojson）：convert_to_dict / _ToolConfig_to_mldev 发外层 camel
// includeServerSideToolInvocations（models.py:3847-3852），model_dump 原样发 snake
// include_server_side_tool_invocations；model_validate 两名都收。以下钉住：camel 与
// snake（含顶层 tool_config 全蛇形）真值都报出且措辞一致（可跨形态去重）；camel 优先于
// snake（加性，len 判据只在 camel 缺席时回填）；false/null/缺席/空壳一律不报（规则 a，
// 避免朴素存在性假阳性）；非 bool 畸形值不引入新拒收路径（json.RawMessage 透传，严格
// 增量）；同族出站不合成该键、functionCallingConfig 照常重建；ANY 单名折叠与 sibling
// retrievalConfig 注记不受扰动。

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// gstiNote 是 includeServerSideToolInvocations 丢弃注记的精确措辞（固定，可去重）。
const gstiNote = "dropped toolConfig.includeServerSideToolInvocations from gemini request: IR carries no server-side tool invocation visibility dimension"

// gstiSDKBody 是官方 google-genai 3.12.0 经 MockTransport 捕获的真实出站请求体
// （convert_to_dict 路径：外层 camel toolConfig + includeServerSideToolInvocations:true，
// 配 get_weather 声明与 ANY 单名 functionCallingConfig），补上代理入站 body.model。
const gstiSDKBody = `{"model":"gemini-2.5-pro","contents":[{"parts":[{"text":"hi"}],"role":"user"}],` +
	`"tools":[{"functionDeclarations":[{"description":"Get weather","name":"get_weather",` +
	`"parameters":{"properties":{"city":{"type":"STRING"}},"type":"OBJECT"}}]}],` +
	`"toolConfig":{"functionCallingConfig":{"allowedFunctionNames":["get_weather"],"mode":"ANY"},` +
	`"includeServerSideToolInvocations":true},"generationConfig":{}}`

// gstiDecode 解码 gemini 请求体，失败即终止。
func gstiDecode(t *testing.T, body string) *ir.Request {
	t.Helper()
	ic, ok := codec.Inbound("gemini")
	if !ok {
		t.Fatal("gemini inbound missing")
	}
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("gemini DecodeRequest: %v", err)
	}
	return req
}

// gstiServerSideNotes 挑出点名 toolConfig.includeServerSideToolInvocations 的注记。
func gstiServerSideNotes(notes []string) []string {
	var out []string
	for _, n := range notes {
		if strings.Contains(n, "toolConfig.includeServerSideToolInvocations") {
			out = append(out, n)
		}
	}
	return out
}

// gstiWantNote 断言恰有一条 includeServerSideToolInvocations 注记且措辞精确匹配。
func gstiWantNote(t *testing.T, req *ir.Request) {
	t.Helper()
	got := gstiServerSideNotes(req.DecodeNotes)
	if len(got) != 1 {
		t.Fatalf("includeServerSideToolInvocations 注记应恰报一条，实得 %d：%v", len(got), req.DecodeNotes)
	}
	if got[0] != gstiNote {
		t.Fatalf("注记措辞不符：\n got %q\nwant %q", got[0], gstiNote)
	}
}

// gstiWantNoNote 断言没有任何 includeServerSideToolInvocations 注记。
func gstiWantNoNote(t *testing.T, req *ir.Request) {
	t.Helper()
	if got := gstiServerSideNotes(req.DecodeNotes); len(got) != 0 {
		t.Fatalf("不应报 includeServerSideToolInvocations 注记，实得：%v", got)
	}
}

// TestR500Q3CServerSideCamelNote 核心失败断言：官方 convert_to_dict 线上形态
// （camel includeServerSideToolInvocations:true）。修复前该键未建模、静默吞掉、
// 零注记（FAIL）；修复后恰报一条精确措辞注记（PASS）。
func TestR500Q3CServerSideCamelNote(t *testing.T) {
	req := gstiDecode(t, `{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],`+
		`"toolConfig":{"includeServerSideToolInvocations":true}}`)
	gstiWantNote(t, req)
}

// TestR500Q3CServerSideSnakeNote 核心失败断言：model_dump 原样蛇形内层键
// include_server_side_tool_invocations:true（外层仍 camel toolConfig）。修复前
// 静默丢（FAIL）；修复后报出，措辞与 camel 完全一致（跨形态可去重）（PASS）。
func TestR500Q3CServerSideSnakeNote(t *testing.T) {
	req := gstiDecode(t, `{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],`+
		`"toolConfig":{"include_server_side_tool_invocations":true}}`)
	gstiWantNote(t, req)
}

// TestR500Q3CServerSideFullSnakeNote 核心失败断言：顶层 tool_config + 内层
// include_server_side_tool_invocations 全蛇形（protojson 原名）同样收下并报出。
func TestR500Q3CServerSideFullSnakeNote(t *testing.T) {
	req := gstiDecode(t, `{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],`+
		`"tool_config":{"include_server_side_tool_invocations":true}}`)
	gstiWantNote(t, req)
}

// TestR500Q3CServerSideSDKWireNote 核心失败断言：官方 SDK 经 MockTransport 捕获的
// 真实完整请求体（get_weather 声明 + ANY 单名 + includeServerSideToolInvocations:true）。
// 修复前整段可见性诉求静默蒸发（FAIL）；修复后报出（PASS）。
func TestR500Q3CServerSideSDKWireNote(t *testing.T) {
	req := gstiDecode(t, gstiSDKBody)
	gstiWantNote(t, req)
}

// TestR500Q3CServerSideCamelPreferred 对照组：camel 与 snake 双键并存时 camelCase
// 优先（len 判据只在 camel 缺席时回填，与 retrievalConfig/functionCallingConfig 同规）。
// camel:true + snake:false → 报一条；camel:false + snake:true → camel 的 false 优先，
// 不报；camel:null + snake:true → camel 的 null 优先，不报。
func TestR500Q3CServerSideCamelPreferred(t *testing.T) {
	req := gstiDecode(t, `{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],`+
		`"toolConfig":{"includeServerSideToolInvocations":true,"include_server_side_tool_invocations":false}}`)
	gstiWantNote(t, req)

	req = gstiDecode(t, `{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],`+
		`"toolConfig":{"includeServerSideToolInvocations":false,"include_server_side_tool_invocations":true}}`)
	gstiWantNoNote(t, req)

	req = gstiDecode(t, `{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],`+
		`"toolConfig":{"includeServerSideToolInvocations":null,"include_server_side_tool_invocations":true}}`)
	gstiWantNoNote(t, req)
}

// TestR500Q3CServerSideFalseNullAbsentNoNote 对照组（规则 a）：false 是显式「不要
// 可见性」、null/缺席是没提要求，一律不算丢弃、不报注记，避免朴素存在性判据假阳性。
func TestR500Q3CServerSideFalseNullAbsentNoNote(t *testing.T) {
	bodies := []string{
		`{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}]}`,
		`{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],"toolConfig":{}}`,
		`{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],"toolConfig":{"functionCallingConfig":{"mode":"AUTO"}}}`,
		`{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],"toolConfig":{"includeServerSideToolInvocations":false}}`,
		`{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],"toolConfig":{"includeServerSideToolInvocations":null}}`,
		`{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],"toolConfig":{"include_server_side_tool_invocations":false}}`,
		`{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],"toolConfig":{"include_server_side_tool_invocations":null}}`,
		`{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],"tool_config":{"include_server_side_tool_invocations":false}}`,
	}
	for i, body := range bodies {
		req := gstiDecode(t, body)
		if got := gstiServerSideNotes(req.DecodeNotes); len(got) != 0 {
			t.Errorf("case %d false/null/缺席不应报注记，实得：%v", i, got)
		}
	}
}

// TestR500Q3CServerSideMalformedNoNewReject 对照组（严格增量）：非 bool 畸形值
// （字符串 "true"、数字 1、对象 {}、数组 []）以 json.RawMessage 透传，不引入新的
// 拒收路径——DecodeRequest 不得报错，且只有字面 JSON true 触发注记，故一律不报。
func TestR500Q3CServerSideMalformedNoNewReject(t *testing.T) {
	bodies := []string{
		`{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],"toolConfig":{"includeServerSideToolInvocations":"true"}}`,
		`{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],"toolConfig":{"includeServerSideToolInvocations":1}}`,
		`{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],"toolConfig":{"includeServerSideToolInvocations":{}}}`,
		`{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],"toolConfig":{"includeServerSideToolInvocations":[]}}`,
		`{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],"toolConfig":{"include_server_side_tool_invocations":"true"}}`,
	}
	for i, body := range bodies {
		ic, ok := codec.Inbound("gemini")
		if !ok {
			t.Fatal("gemini inbound missing")
		}
		req, err := ic.DecodeRequest([]byte(body))
		if err != nil {
			t.Errorf("case %d 畸形值不应引入新拒收路径，却报错：%v", i, err)
			continue
		}
		if got := gstiServerSideNotes(req.DecodeNotes); len(got) != 0 {
			t.Errorf("case %d 非字面 true 不应报注记，实得：%v", i, got)
		}
	}
}

// TestR500Q3CServerSideNotForwarded 对照组（note-only 纪律）：收下但不转发。同族
// gemini 出站不得合成 includeServerSideToolInvocations / include_server_side_tool_invocations
// 任何键；functionCallingConfig 照常重建（ANY 单名 → ANY + get_weather 白名单）。
func TestR500Q3CServerSideNotForwarded(t *testing.T) {
	req := gstiDecode(t, gstiSDKBody)
	oc, ok := codec.Outbound("gemini")
	if !ok {
		t.Fatal("gemini outbound missing")
	}
	body, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("gemini EncodeRequest: %v", err)
	}
	s := string(body)
	for _, unwanted := range []string{"includeServerSideToolInvocations", "include_server_side_tool_invocations", "ServerSideToolInvocations"} {
		if strings.Contains(s, unwanted) {
			t.Errorf("同族出站不应携带服务端工具调用可见性维度，却出现 %q：%s", unwanted, s)
		}
	}
	if !strings.Contains(s, `"functionCallingConfig"`) || !strings.Contains(s, `"ANY"`) || !strings.Contains(s, "get_weather") {
		t.Errorf("functionCallingConfig 应照常重建（ANY + get_weather）：%s", s)
	}
}

// TestR500Q3CServerSideFunctionCallingUnchanged 对照组：includeServerSideToolInvocations
// 在场不扰动既有 functionCallingConfig 语义（ANY 单名折叠为指名 tool choice）。
func TestR500Q3CServerSideFunctionCallingUnchanged(t *testing.T) {
	req := gstiDecode(t, gstiSDKBody)
	if req.ToolChoice == nil || req.ToolChoice.Mode != ir.ToolChoiceTool || req.ToolChoice.Name != "get_weather" {
		t.Fatalf("ANY 单名折叠被扰动：%+v", req.ToolChoice)
	}
	if len(req.Tools) != 1 {
		t.Fatalf("get_weather 声明应存活，实得 tools=%d", len(req.Tools))
	}
}

// TestR500Q3CServerSideRetrievalNoteUnchanged 对照组（候选独立性）：sibling
// retrievalConfig 注记与 includeServerSideToolInvocations 注记各自独立报出，措辞互不
// 扰动。retrievalConfig 既有精确措辞不变，新注记叠加其后。
func TestR500Q3CServerSideRetrievalNoteUnchanged(t *testing.T) {
	req := gstiDecode(t, `{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],`+
		`"toolConfig":{"retrievalConfig":{"latLng":{"latitude":37.7749,"longitude":-122.4194},"languageCode":"en-US"},`+
		`"includeServerSideToolInvocations":true}}`)
	gstiWantNote(t, req)
	var retrieval []string
	for _, n := range req.DecodeNotes {
		if strings.Contains(n, "toolConfig.retrievalConfig") {
			retrieval = append(retrieval, n)
		}
	}
	want := "dropped toolConfig.retrievalConfig from gemini request: IR carries no retrieval-location dimension (languageCode=en-US, latitude=37.7749, longitude=-122.4194)"
	if len(retrieval) != 1 || retrieval[0] != want {
		t.Fatalf("retrievalConfig 注记被扰动：\n got %v\nwant [%q]", retrieval, want)
	}
}
