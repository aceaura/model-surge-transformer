package codec_test

// Placement: backend/codec/r389sa_imageconfig_note_test.go
// Package: codec_test
//
// gemini 入站请求的 generationConfig.imageConfig（官方 GenerateContentConfig.
// image_config → ImageConfig：aspectRatio/imageSize/personGeneration 等图像生成
// 调参）在 wireGenerateCfg 上没有槽位，json.Unmarshal 静默吞掉，DecodeNotes 无
// 任何注记——客户端显式设置的宽高比/尺寸/人物生成策略静默落空，与同结构里
// safetySettings/cachedContent 无槽位必报 drop 注记的纪律不对称。以下钉住：入站
// 收下并按 键=值 报出丢弃；子键与顶层 generation_config 的 camel/snake 双别名
// （camelCase 优先）；null/缺席/空壳对象不误报；出站（同族与跨族）绝不回写
// imageConfig（不转发纪律）。对照组钉住无 imageConfig 不误报、出站零泄漏。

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

func r389saDecode(t *testing.T, body string) *ir.Request {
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

func r389saHasNote(notes []string, sub string) bool {
	for _, n := range notes {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

func r389saEncodeMap(t *testing.T, proto string, req *ir.Request) map[string]any {
	t.Helper()
	oc, ok := codec.Outbound(proto)
	if !ok {
		t.Fatalf("outbound %q missing", proto)
	}
	body, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("%s EncodeRequest: %v", proto, err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("unmarshal %s body: %v", proto, err)
	}
	return m
}

const r389saBase = `"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"text":"draw a cat"}]}]`

// camelCase imageConfig：三个核心调参都要在注记里按 键=值 可核对。
func TestR389SAImageConfigDropNote(t *testing.T) {
	body := `{` + r389saBase + `,"generationConfig":{"responseModalities":["TEXT","IMAGE"],` +
		`"imageConfig":{"aspectRatio":"16:9","imageSize":"2K","personGeneration":"ALLOW_ADULT"}}}`
	req := r389saDecode(t, body)
	if !r389saHasNote(req.DecodeNotes, "dropped imageConfig from gemini request") {
		t.Fatalf("imageConfig 静默丢弃无注记：%v", req.DecodeNotes)
	}
	for _, kv := range []string{"aspectRatio=16:9", "imageSize=2K", "personGeneration=ALLOW_ADULT"} {
		if !r389saHasNote(req.DecodeNotes, kv) {
			t.Errorf("注记没带全 键=值 %q：%v", kv, req.DecodeNotes)
		}
	}
}

// protojson snake_case：顶层 generation_config + 内层 image_config 与子键蛇形别名。
func TestR389SAImageConfigSnakeAlias(t *testing.T) {
	body := `{` + r389saBase + `,"generation_config":{"image_config":` +
		`{"aspect_ratio":"9:16","image_size":"1K","person_generation":"ALLOW_NONE"}}}`
	req := r389saDecode(t, body)
	if !r389saHasNote(req.DecodeNotes, "dropped imageConfig from gemini request") {
		t.Fatalf("snake_case image_config 没被收下报出：%v", req.DecodeNotes)
	}
	for _, kv := range []string{"aspectRatio=9:16", "imageSize=1K", "personGeneration=ALLOW_NONE"} {
		if !r389saHasNote(req.DecodeNotes, kv) {
			t.Errorf("snake 子键没归一成 camel 键=值 %q：%v", kv, req.DecodeNotes)
		}
	}
}

// 子键 camelCase 与 snake_case 并存时 camelCase 优先（与既有别名同规）。
func TestR389SAImageConfigCamelWins(t *testing.T) {
	body := `{` + r389saBase + `,"generationConfig":{"imageConfig":` +
		`{"aspectRatio":"16:9","aspect_ratio":"4:3","imageSize":"2K","image_size":"512"}}}`
	req := r389saDecode(t, body)
	if !r389saHasNote(req.DecodeNotes, "aspectRatio=16:9") || !r389saHasNote(req.DecodeNotes, "imageSize=2K") {
		t.Fatalf("camelCase 子键没优先：%v", req.DecodeNotes)
	}
	if r389saHasNote(req.DecodeNotes, "aspectRatio=4:3") || r389saHasNote(req.DecodeNotes, "imageSize=512") {
		t.Errorf("snake 子键不该盖过 camelCase：%v", req.DecodeNotes)
	}
}

// 顶层 generationConfig 与 generation_config 并存时 camelCase 优先。
func TestR389SAImageConfigTopCamelWins(t *testing.T) {
	body := `{` + r389saBase + `,"generationConfig":{"imageConfig":{"aspectRatio":"16:9"}},` +
		`"generation_config":{"image_config":{"aspectRatio":"1:1"}}}`
	req := r389saDecode(t, body)
	if !r389saHasNote(req.DecodeNotes, "aspectRatio=16:9") {
		t.Fatalf("顶层 camelCase generationConfig 没优先：%v", req.DecodeNotes)
	}
	if r389saHasNote(req.DecodeNotes, "aspectRatio=1:1") {
		t.Errorf("顶层 snake generation_config 不该盖过 camelCase：%v", req.DecodeNotes)
	}
}

// 对照组：无 imageConfig 不误报（注记当且仅当真实载荷）。
func TestR389SAImageConfigAbsentNoNote(t *testing.T) {
	body := `{` + r389saBase + `,"generationConfig":{"temperature":0.7}}`
	req := r389saDecode(t, body)
	if r389saHasNote(req.DecodeNotes, "dropped imageConfig") {
		t.Errorf("无 imageConfig 不该报注记：%v", req.DecodeNotes)
	}
}

// null 归一为缺席：不报注记。
func TestR389SAImageConfigNullNoNote(t *testing.T) {
	body := `{` + r389saBase + `,"generationConfig":{"imageConfig":null}}`
	req := r389saDecode(t, body)
	if r389saHasNote(req.DecodeNotes, "dropped imageConfig") {
		t.Errorf("imageConfig:null 不该报注记：%v", req.DecodeNotes)
	}
}

// 空壳对象（无任何子键）不算丢弃：不报注记（与 logprobsResult 空壳不计数同规）。
func TestR389SAImageConfigEmptyNoNote(t *testing.T) {
	body := `{` + r389saBase + `,"generationConfig":{"imageConfig":{}}}`
	req := r389saDecode(t, body)
	if r389saHasNote(req.DecodeNotes, "dropped imageConfig") {
		t.Errorf("imageConfig:{} 空壳不该报注记：%v", req.DecodeNotes)
	}
}

// 注记随 IR Clone 保全（跨族转发取克隆体，注记不能丢）。
func TestR389SAImageConfigNoteSurvivesClone(t *testing.T) {
	body := `{` + r389saBase + `,"generationConfig":{"imageConfig":{"aspectRatio":"21:9"}}}`
	req := r389saDecode(t, body)
	cloned := req.Clone()
	if !r389saHasNote(cloned.DecodeNotes, "aspectRatio=21:9") {
		t.Fatalf("Clone 后 imageConfig 注记丢失：%v", cloned.DecodeNotes)
	}
}

// 不转发纪律：同族 gemini 与跨族 chat/responses/anthropic 出站都绝不回写 imageConfig。
func TestR389SAImageConfigNoOutboundLeak(t *testing.T) {
	body := `{` + r389saBase + `,"generationConfig":{"responseModalities":["TEXT","IMAGE"],` +
		`"imageConfig":{"aspectRatio":"16:9","imageSize":"2K","personGeneration":"ALLOW_ADULT"}}}`
	req := r389saDecode(t, body)
	for _, proto := range []string{"gemini", "chat_completions", "responses", "anthropic"} {
		m := r389saEncodeMap(t, proto, req.Clone())
		raw, err := json.Marshal(m)
		if err != nil {
			t.Fatalf("marshal %s: %v", proto, err)
		}
		if strings.Contains(string(raw), "imageConfig") || strings.Contains(string(raw), "image_config") ||
			strings.Contains(string(raw), "aspectRatio") || strings.Contains(string(raw), "personGeneration") {
			t.Errorf("%s 出站泄漏了 imageConfig 调参：%s", proto, raw)
		}
	}
}
