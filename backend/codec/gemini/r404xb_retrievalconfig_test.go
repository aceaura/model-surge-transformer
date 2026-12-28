// Placement: backend/codec/gemini/r404xb_retrievalconfig_test.go
// Package: gemini（内部测试包，与生产代码同名）。
//
// gemini 请求 toolConfig.retrievalConfig（官方 google-genai types.RetrievalConfig：
// lat_lng={latitude,longitude} / language_code，检索类工具的位置/语言偏置）入站
// 采集与丢弃注记如实性。IR 无检索位置/语言维度，同族出站也不承载：与
// safetySettings/cachedContent/imageConfig 同纪律——收下、不转发、按 键=值 报一条
// 可去重注记；camel/snake 双键（官方 SDK 线上形态外 camel retrievalConfig + 内
// snake lat_lng/language_code）、null/缺席/空壳归一、显式 0 坐标照常计入。
package gemini

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// r404xbDecode 解码 gemini 请求体，失败即终止。
func r404xbDecode(t *testing.T, body string) *ir.Request {
	t.Helper()
	req, err := DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("DecodeRequest 失败：%v", err)
	}
	return req
}

// r404xbRetrievalNotes 挑出点名 toolConfig.retrievalConfig 的注记。
func r404xbRetrievalNotes(notes []string) []string {
	var out []string
	for _, n := range notes {
		if strings.Contains(n, "toolConfig.retrievalConfig") {
			out = append(out, n)
		}
	}
	return out
}

// r404xbWantNote 断言恰有一条 retrievalConfig 注记且措辞精确匹配。
func r404xbWantNote(t *testing.T, req *ir.Request, want string) {
	t.Helper()
	got := r404xbRetrievalNotes(req.DecodeNotes)
	if len(got) != 1 {
		t.Fatalf("retrievalConfig 注记应恰报一条，实得 %d：%v", len(got), req.DecodeNotes)
	}
	if got[0] != want {
		t.Fatalf("注记措辞不符：\n got %q\nwant %q", got[0], want)
	}
}

const r404xbFullNote = "dropped toolConfig.retrievalConfig from gemini request: IR carries no retrieval-location dimension (languageCode=en-US, latitude=37.7749, longitude=-122.4194)"

// TestR404XBRetrievalConfigCamelNote 全 camel 形态：三个点名值各以 键=值 报出，
// 恰一条注记（可去重措辞）。
func TestR404XBRetrievalConfigCamelNote(t *testing.T) {
	req := r404xbDecode(t, `{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"text":"hi"}]}],`+
		`"toolConfig":{"retrievalConfig":{"latLng":{"latitude":37.7749,"longitude":-122.4194},"languageCode":"en-US"}}}`)
	r404xbWantNote(t, req, r404xbFullNote)
}

// TestR404XBRetrievalConfigSDKWireNote 官方 google-genai 3.12.0 线上形态：外层
// camel retrievalConfig、内层 snake lat_lng/language_code（model_dump 原样发出）。
// 注记措辞与全 camel 完全一致（同一组设置同一措辞，跨形态可去重）。
func TestR404XBRetrievalConfigSDKWireNote(t *testing.T) {
	req := r404xbDecode(t, `{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"text":"hi"}]}],`+
		`"toolConfig":{"retrievalConfig":{"lat_lng":{"latitude":37.7749,"longitude":-122.4194},"language_code":"en-US"}}}`)
	r404xbWantNote(t, req, r404xbFullNote)
}

// TestR404XBRetrievalConfigFullSnakeNote 顶层 tool_config + retrieval_config 全
// snake（protojson 原名）同样收下并报出，措辞与 camel 一致。
func TestR404XBRetrievalConfigFullSnakeNote(t *testing.T) {
	req := r404xbDecode(t, `{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"text":"hi"}]}],`+
		`"tool_config":{"retrieval_config":{"lat_lng":{"latitude":37.7749,"longitude":-122.4194},"language_code":"en-US"}}}`)
	r404xbWantNote(t, req, r404xbFullNote)
}

// TestR404XBRetrievalConfigCamelPreferred camel 与 snake 双键并存时 camelCase
// 优先（与 functionCallingConfig 双名同规），只报一条、值取 camel 侧。
func TestR404XBRetrievalConfigCamelPreferred(t *testing.T) {
	req := r404xbDecode(t, `{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"text":"hi"}]}],`+
		`"toolConfig":{"retrievalConfig":{"latLng":{"latitude":1.5,"longitude":2.5},"languageCode":"fr-FR"},`+
		`"retrieval_config":{"lat_lng":{"latitude":9,"longitude":9},"language_code":"de-DE"}}}`)
	r404xbWantNote(t, req, "dropped toolConfig.retrievalConfig from gemini request: IR carries no retrieval-location dimension (languageCode=fr-FR, latitude=1.5, longitude=2.5)")
}

// TestR404XBRetrievalConfigPartialNote 只给部分子键：给了什么报什么，不补造缺席值。
func TestR404XBRetrievalConfigPartialNote(t *testing.T) {
	req := r404xbDecode(t, `{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"text":"hi"}]}],`+
		`"toolConfig":{"retrievalConfig":{"languageCode":"en-US"}}}`)
	r404xbWantNote(t, req, "dropped toolConfig.retrievalConfig from gemini request: IR carries no retrieval-location dimension (languageCode=en-US)")

	req = r404xbDecode(t, `{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"text":"hi"}]}],`+
		`"toolConfig":{"retrievalConfig":{"latLng":{"latitude":37.7749}}}}`)
	r404xbWantNote(t, req, "dropped toolConfig.retrievalConfig from gemini request: IR carries no retrieval-location dimension (latitude=37.7749)")
}

// TestR404XBRetrievalConfigZeroCoords 显式 0 坐标是合法 WGS84 值（几内亚湾原点），
// 指针判据区分「给了 0」与「没给」，照常计入注记。
func TestR404XBRetrievalConfigZeroCoords(t *testing.T) {
	req := r404xbDecode(t, `{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"text":"hi"}]}],`+
		`"toolConfig":{"retrievalConfig":{"latLng":{"latitude":0,"longitude":0}}}}`)
	r404xbWantNote(t, req, "dropped toolConfig.retrievalConfig from gemini request: IR carries no retrieval-location dimension (latitude=0, longitude=0)")
}

// TestR404XBRetrievalConfigUnknownKeysNote 非空对象只带未点名子键：仍报出存在性
// 并列出键名（与 imageConfig 未点名子键同规），绝不静默丢弃。
func TestR404XBRetrievalConfigUnknownKeysNote(t *testing.T) {
	req := r404xbDecode(t, `{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"text":"hi"}]}],`+
		`"toolConfig":{"retrievalConfig":{"futureKnob":"x"}}}`)
	r404xbWantNote(t, req, "dropped toolConfig.retrievalConfig from gemini request: IR carries no retrieval-location dimension (futureKnob)")
}

// TestR404XBRetrievalConfigEmptyShellNoNote 对照组：null/缺席/空壳（含嵌套空壳、
// 空串、全 null 子键）一律不算丢弃、不报注记，避免朴素存在性判据假阳性。
func TestR404XBRetrievalConfigEmptyShellNoNote(t *testing.T) {
	bodies := []string{
		`{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"text":"hi"}]}]}`,
		`{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"text":"hi"}]}],"toolConfig":{}}`,
		`{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"text":"hi"}]}],"toolConfig":{"functionCallingConfig":{"mode":"AUTO"}}}`,
		`{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"text":"hi"}]}],"toolConfig":{"retrievalConfig":null}}`,
		`{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"text":"hi"}]}],"toolConfig":{"retrieval_config":null}}`,
		`{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"text":"hi"}]}],"toolConfig":{"retrievalConfig":{}}}`,
		`{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"text":"hi"}]}],"toolConfig":{"retrievalConfig":{"latLng":{}}}}`,
		`{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"text":"hi"}]}],"toolConfig":{"retrievalConfig":{"lat_lng":{},"language_code":""}}}`,
		`{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"text":"hi"}]}],"toolConfig":{"retrievalConfig":{"languageCode":""}}}`,
		`{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"text":"hi"}]}],"toolConfig":{"retrievalConfig":{"latLng":null,"languageCode":null}}}`,
	}
	for i, body := range bodies {
		req := r404xbDecode(t, body)
		if got := r404xbRetrievalNotes(req.DecodeNotes); len(got) != 0 {
			t.Errorf("case %d 空壳/缺席不应报注记，实得：%v", i, got)
		}
	}
}

// TestR404XBRetrievalConfigNotForwarded 对照组：note-only 纪律——收下但不转发。
// 同族 gemini 出站不得合成 retrievalConfig/latLng/languageCode 任何键；
// functionCallingConfig 照常重建。
func TestR404XBRetrievalConfigNotForwarded(t *testing.T) {
	req := r404xbDecode(t, `{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"text":"hi"}]}],`+
		`"tools":[{"functionDeclarations":[{"name":"get_weather","description":"w","parameters":{"type":"object","properties":{}}}]}],`+
		`"toolConfig":{"retrievalConfig":{"latLng":{"latitude":37.7749,"longitude":-122.4194},"languageCode":"en-US"},`+
		`"functionCallingConfig":{"mode":"AUTO"}}}`)
	body, err := (outboundCodec{}).EncodeRequest(req)
	if err != nil {
		t.Fatalf("gemini EncodeRequest 失败：%v", err)
	}
	s := string(body)
	for _, unwanted := range []string{"retrievalConfig", "retrieval_config", "latLng", "lat_lng", "languageCode", "language_code", "37.7749", "en-US"} {
		if strings.Contains(s, unwanted) {
			t.Errorf("同族出站不应携带 retrievalConfig 维度，却出现 %q：%s", unwanted, s)
		}
	}
	if !strings.Contains(s, `"functionCallingConfig"`) || !strings.Contains(s, `"AUTO"`) {
		t.Errorf("functionCallingConfig 应照常重建：%s", s)
	}
}

// TestR404XBRetrievalConfigFunctionCallingUnchanged 对照组：retrievalConfig 在场
// 不扰动既有 functionCallingConfig 语义（ANY 单名折叠为指名 tool choice）。
func TestR404XBRetrievalConfigFunctionCallingUnchanged(t *testing.T) {
	req := r404xbDecode(t, `{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"text":"hi"}]}],`+
		`"tools":[{"functionDeclarations":[{"name":"get_weather","description":"w","parameters":{"type":"object","properties":{}}}]}],`+
		`"toolConfig":{"retrievalConfig":{"languageCode":"en-US"},"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":["get_weather"]}}}`)
	if req.ToolChoice == nil || req.ToolChoice.Mode != ir.ToolChoiceTool || req.ToolChoice.Name != "get_weather" {
		t.Fatalf("ANY 单名折叠被扰动：%+v", req.ToolChoice)
	}
}
