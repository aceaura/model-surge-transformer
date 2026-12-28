// Placement: backend/codec/r401wa_video_content_layers_test.go
// Package: codec_test (external test package; blank-imports the four families
// for registry).
//
// gemini 请求入站对 Part.videoMetadata 只建模 fps/startOffset/endOffset，官方
// google-genai SDK（3.12.0）VideoMetadata.content_layers（list[VideoMetadataContentLayer]，
// FRAMES/AUDIO/TRANSCRIPT/CONTENT_LAYER_UNSPECIFIED）被静默吞掉：同族 gemini 往返
// 只剩 fps，模型按官方默认层 [FRAMES,AUDIO] 处理而非客户端指定的 TRANSCRIPT 等，
// 且无任何注记（跨族 videoMetadata 维度注记只在 name!=gemini 触发，同族不报）。
// 内层蛇形 content_layers 是 SDK model_dump 真实线上形状，camelCase contentLayers
// 是 protojson 形状，两者都须收下（camel 优先，与 mediaResolution.num_tokens 同口径）。
// 修复后：content_layers 随 IR.Media.VideoMetadata 规范化 JSON 透传，同族往返保全
// （出站归一 camelCase、不泄漏蛇形键），空表/null 与缺席同归（官方语义等价），
// 跨族仍由既有 videoMetadata/mediaResolution 维度注记报损。对照组钉住既有
// fps/startOffset/endOffset camelCase 往返不变、无元数据媒体不误合成、跨族注记仍在。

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

// r401waDecode 解码 gemini 请求体。
func r401waDecode(t *testing.T, body string) *ir.Request {
	t.Helper()
	ic, ok := codec.Inbound("gemini")
	if !ok {
		t.Fatal("gemini inbound not registered")
	}
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("gemini decode: %v", err)
	}
	return req
}

// r401waGeminiPart0 同族回编并取首条 content 的首个 part 与注记。
func r401waGeminiPart0(t *testing.T, req *ir.Request) (map[string]any, []string) {
	t.Helper()
	oc, ok := codec.Outbound("gemini")
	if !ok {
		t.Fatal("gemini outbound not registered")
	}
	body, notes, err := oc.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("gemini encode: %v", err)
	}
	var w struct {
		Contents []struct {
			Parts []map[string]any `json:"parts"`
		} `json:"contents"`
	}
	if err := json.Unmarshal(body, &w); err != nil {
		t.Fatalf("unmarshal gemini body: %v body=%s", err, body)
	}
	if len(w.Contents) == 0 || len(w.Contents[0].Parts) == 0 {
		t.Fatalf("no parts in gemini body: %s", body)
	}
	return w.Contents[0].Parts[0], notes
}

// r401waVideoMeta 取 part 的 videoMetadata 子对象（缺席返回 nil）。
func r401waVideoMeta(t *testing.T, part map[string]any) map[string]any {
	t.Helper()
	vm, _ := part["videoMetadata"].(map[string]any)
	return vm
}

// r401waLayers 把 videoMetadata.contentLayers 读成字符串切片（缺席返回 nil）。
func r401waLayers(t *testing.T, vm map[string]any) []string {
	t.Helper()
	if vm == nil {
		return nil
	}
	raw, ok := vm["contentLayers"].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		s, _ := v.(string)
		out = append(out, s)
	}
	return out
}

func r401waEqLayers(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// r401waMediaReq 构造带单个 inlineData 视频 part 的 gemini 请求，videoMetadata 内层由参数给定。
func r401waMediaReq(videoMeta string) string {
	return `{"model":"gemini-3-pro-preview","contents":[{"role":"user","parts":[` +
		`{"inlineData":{"mimeType":"video/mp4","data":"AAAA"},"videoMetadata":` + videoMeta + `}` +
		`]}]}`
}

// TestR401WAContentLayersSnakeRoundtrip 钉住 SDK 真实蛇形 content_layers 同族往返保全。
func TestR401WAContentLayersSnakeRoundtrip(t *testing.T) {
	req := r401waDecode(t, r401waMediaReq(`{"fps":2,"content_layers":["FRAMES","TRANSCRIPT"]}`))
	part, notes := r401waGeminiPart0(t, req)
	vm := r401waVideoMeta(t, part)
	if vm == nil {
		t.Fatalf("videoMetadata dropped entirely (notes=%v)", notes)
	}
	got := r401waLayers(t, vm)
	if !r401waEqLayers(got, []string{"FRAMES", "TRANSCRIPT"}) {
		t.Errorf("content_layers silently lost on same-family roundtrip: contentLayers=%v, want [FRAMES TRANSCRIPT] (notes=%v)", got, notes)
	}
	if vm["fps"] != float64(2) {
		t.Errorf("fps = %v, want 2 (must remain intact)", vm["fps"])
	}
	if _, leaked := vm["content_layers"]; leaked {
		t.Errorf("outbound leaked snake content_layers key: %v", vm)
	}
}

// TestR401WAContentLayersCamelRoundtrip 钉住 protojson camelCase contentLayers 同族往返保全。
func TestR401WAContentLayersCamelRoundtrip(t *testing.T) {
	req := r401waDecode(t, r401waMediaReq(`{"fps":1.5,"contentLayers":["AUDIO"]}`))
	part, _ := r401waGeminiPart0(t, req)
	vm := r401waVideoMeta(t, part)
	got := r401waLayers(t, vm)
	if !r401waEqLayers(got, []string{"AUDIO"}) {
		t.Errorf("camel contentLayers lost on roundtrip: %v, want [AUDIO]", got)
	}
	if vm["fps"] != float64(1.5) {
		t.Errorf("fps = %v, want 1.5", vm["fps"])
	}
}

// TestR401WAContentLayersCamelPriority 双名同给时 camelCase 优先（与 num_tokens 同口径）。
func TestR401WAContentLayersCamelPriority(t *testing.T) {
	req := r401waDecode(t, r401waMediaReq(`{"contentLayers":["AUDIO"],"content_layers":["TRANSCRIPT"]}`))
	part, _ := r401waGeminiPart0(t, req)
	vm := r401waVideoMeta(t, part)
	got := r401waLayers(t, vm)
	if !r401waEqLayers(got, []string{"AUDIO"}) {
		t.Errorf("camel priority broken: contentLayers=%v, want [AUDIO] (camel wins over snake)", got)
	}
}

// TestR401WAContentLayersOnly 仅 content_layers（无 fps）也须保全，videoMetadata 不被清空。
func TestR401WAContentLayersOnly(t *testing.T) {
	req := r401waDecode(t, r401waMediaReq(`{"content_layers":["TRANSCRIPT"]}`))
	part, notes := r401waGeminiPart0(t, req)
	vm := r401waVideoMeta(t, part)
	if vm == nil {
		t.Fatalf("content_layers-only videoMetadata dropped (notes=%v)", notes)
	}
	got := r401waLayers(t, vm)
	if !r401waEqLayers(got, []string{"TRANSCRIPT"}) {
		t.Errorf("content_layers-only lost: contentLayers=%v, want [TRANSCRIPT]", got)
	}
}

// TestR401WAContentLayersEmptyNullFold 空表/null 与缺席同归（官方默认语义等价），fps 仍保全。
// 对照组：pre-fix 即通过（空表/null 本就被丢成缺席）。
func TestR401WAContentLayersEmptyNullFold(t *testing.T) {
	for _, inner := range []string{`{"fps":3,"content_layers":[]}`, `{"fps":3,"content_layers":null}`} {
		req := r401waDecode(t, r401waMediaReq(inner))
		part, _ := r401waGeminiPart0(t, req)
		vm := r401waVideoMeta(t, part)
		if vm == nil {
			t.Fatalf("videoMetadata dropped for %s", inner)
		}
		if _, present := vm["contentLayers"]; present {
			t.Errorf("empty/null content_layers should fold to absent, got %v (input %s)", vm, inner)
		}
		if vm["fps"] != float64(3) {
			t.Errorf("fps = %v, want 3 (input %s)", vm["fps"], inner)
		}
	}
}

// TestR401WAControlFpsOffsetsUnchanged 对照组：既有 fps/startOffset/endOffset camelCase
// 往返不变，无 videoMetadata 的媒体 part 不误合成 contentLayers。pre-fix 即通过。
func TestR401WAControlFpsOffsetsUnchanged(t *testing.T) {
	req := r401waDecode(t, r401waMediaReq(`{"fps":2,"startOffset":"5s","endOffset":"10.5s"}`))
	part, _ := r401waGeminiPart0(t, req)
	vm := r401waVideoMeta(t, part)
	if vm == nil {
		t.Fatal("control videoMetadata dropped")
	}
	if vm["fps"] != float64(2) || vm["startOffset"] != "5s" || vm["endOffset"] != "10.5s" {
		t.Errorf("existing fps/offsets roundtrip changed: %v", vm)
	}
	if _, stamped := vm["contentLayers"]; stamped {
		t.Errorf("control without content_layers got synthesized contentLayers: %v", vm)
	}

	// 无 videoMetadata 的媒体 part 不应被 stamped。
	bare := r401waDecode(t, `{"model":"gemini-3-pro-preview","contents":[{"role":"user","parts":[`+
		`{"inlineData":{"mimeType":"video/mp4","data":"AAAA"}}]}]}`)
	bp, _ := r401waGeminiPart0(t, bare)
	if _, stamped := bp["videoMetadata"]; stamped {
		t.Errorf("bare media part got videoMetadata stamped: %v", bp)
	}
}

// TestR401WAContentLayersCrossFamilyNote 对照组：跨族仍由既有 videoMetadata/mediaResolution
// 维度注记报损（content_layers 属 per-part video clip metadata）。pre-fix 即通过。
func TestR401WAContentLayersCrossFamilyNote(t *testing.T) {
	req := r401waDecode(t, r401waMediaReq(`{"fps":2,"content_layers":["TRANSCRIPT"]}`))
	oc, ok := codec.Outbound("chat_completions")
	if !ok {
		t.Fatal("chat_completions outbound not registered")
	}
	_, notes, err := oc.(codec.LossyEncoder).EncodeRequestLossy(req.Clone())
	if err != nil {
		t.Fatalf("chat encode: %v", err)
	}
	found := false
	for _, n := range notes {
		if strings.Contains(n, "part videoMetadata/mediaResolution") {
			found = true
		}
	}
	if !found {
		t.Errorf("cross-family videoMetadata dimension note missing: notes=%v", notes)
	}
}
