// Placement: backend/codec/r383qc_gemini_new_generation_knobs_test.go
// Package:   codec_test
//
// R383QC：Gemini 较新的 generationConfig 级生成旋钮 audioTimestamp /
// enableAffectiveDialog / mediaResolution（官方 google-genai 3.12.0 GenerationConfig
// 证实：audio_timestamp bool、enable_affective_dialog bool、media_resolution
// MediaResolution 枚举；wire 别名 audioTimestamp / enableAffectiveDialog /
// mediaResolution）。此前三者 neither 建模 nor 注记：wireGenerateCfg 无字段，
// json.Unmarshal 静默吞掉，入站 DecodeNotes 为空——客户端显式开启的音频时间戳 /
// 情感对话 / 生成级媒体分辨率档无声蒸发，同族 gemini→gemini 也丢。与 Part 级
// mediaResolution（r224 已建模）是两条独立维度。修复按 safetySettings /
// cachedContent / multiSpeakerVoiceConfig 既有 note-only 纪律：入站收下、不转发、
// 报出（IR 无对应维度），camelCase 与 snake_case 双键都收，null/缺席归一不报。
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

// r383qcGeminiReq 构造一个带 generationConfig 旋钮的 gemini 入站请求体。
func r383qcGeminiReq(genCfg string) string {
	return `{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":` + genCfg + `}`
}

// r383qcDecode 走真实 gemini 入站解码器。
func r383qcDecode(t *testing.T, body string) *ir.Request {
	t.Helper()
	ic, ok := codec.Inbound(codec.ProtocolGemini)
	if !ok {
		t.Fatal("gemini inbound not registered")
	}
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("gemini DecodeRequest: %v", err)
	}
	return req
}

// r383qcNotesJoin 把 DecodeNotes 拼成单串便于子串断言。
func r383qcNotesJoin(req *ir.Request) string {
	return strings.Join(req.DecodeNotes, "\n")
}

// r383qcCountNote 数某子串在 DecodeNotes 中出现的条数（恰好一次纪律）。
func r383qcCountNote(req *ir.Request, sub string) int {
	n := 0
	for _, note := range req.DecodeNotes {
		if strings.Contains(note, sub) {
			n++
		}
	}
	return n
}

// TestR383QCInboundDropNoteNewKnobs 锁定：三个较新旋钮入站必须报出丢弃注记，
// 且点名键=值。camelCase 与 snake_case 双键都要收。pre-fix 静默吞掉 → FAIL。
func TestR383QCInboundDropNoteNewKnobs(t *testing.T) {
	camel := r383qcGeminiReq(`{"audioTimestamp":true,"enableAffectiveDialog":true,"mediaResolution":"MEDIA_RESOLUTION_LOW"}`)
	req := r383qcDecode(t, camel)
	joined := r383qcNotesJoin(req)
	for _, want := range []string{
		"dropped gemini generationConfig",
		"audioTimestamp=true",
		"enableAffectiveDialog=true",
		"mediaResolution=MEDIA_RESOLUTION_LOW",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("camelCase: decode note missing %q, got %#v", want, req.DecodeNotes)
		}
	}

	// snake_case 别名（protojson 原名）同样要收并报出。
	snake := r383qcGeminiReq(`{"audio_timestamp":true,"enable_affective_dialog":false,"media_resolution":"MEDIA_RESOLUTION_HIGH"}`)
	reqS := r383qcDecode(t, snake)
	joinedS := r383qcNotesJoin(reqS)
	for _, want := range []string{
		"audioTimestamp=true",
		"enableAffectiveDialog=false",
		"mediaResolution=MEDIA_RESOLUTION_HIGH",
	} {
		if !strings.Contains(joinedS, want) {
			t.Errorf("snake_case: decode note missing %q, got %#v", want, reqS.DecodeNotes)
		}
	}
}

// TestR383QCNoteReportedExactlyOnce 锁定：同一组旋钮的丢弃注记恰好一条（可被
// DedupeNotes 去重），不刷屏。pre-fix 0 条 → FAIL。
func TestR383QCNoteReportedExactlyOnce(t *testing.T) {
	body := r383qcGeminiReq(`{"audioTimestamp":true,"enableAffectiveDialog":true,"mediaResolution":"MEDIA_RESOLUTION_MEDIUM"}`)
	req := r383qcDecode(t, body)
	if n := r383qcCountNote(req, "dropped gemini generationConfig"); n != 1 {
		t.Errorf("expected exactly 1 generationConfig knob drop note, got %d: %#v", n, req.DecodeNotes)
	}
}

// TestR383QCKnobsNotCarriedOutbound 锁定：旋钮 IR 无维度，出站（同族 gemini 与
// 跨族）线格式都不得携带；丢弃在入站注记里如实报出。wire 不携带 pre/post 都成立，
// 但入站注记 pre-fix 缺失 → 整体 FAIL。
func TestR383QCKnobsNotCarriedOutbound(t *testing.T) {
	body := r383qcGeminiReq(`{"audioTimestamp":true,"enableAffectiveDialog":true,"mediaResolution":"MEDIA_RESOLUTION_LOW"}`)
	req := r383qcDecode(t, body)
	if !strings.Contains(r383qcNotesJoin(req), "dropped gemini generationConfig") {
		t.Errorf("inbound drop note missing: %#v", req.DecodeNotes)
	}
	for _, target := range []string{codec.ProtocolGemini, codec.ProtocolAnthropic, codec.ProtocolChatCompletions, codec.ProtocolResponses} {
		oc, ok := codec.Outbound(target)
		if !ok {
			t.Fatalf("no outbound %s", target)
		}
		out, _, err := oc.(codec.LossyEncoder).EncodeRequestLossy(req.Clone())
		if err != nil {
			t.Fatalf("%s EncodeRequestLossy: %v", target, err)
		}
		var m map[string]any
		if err := json.Unmarshal(out, &m); err != nil {
			t.Fatal(err)
		}
		// 顶层与 generationConfig 内都不得泄漏这三个键。
		for _, key := range []string{"audioTimestamp", "enableAffectiveDialog", "mediaResolution"} {
			if _, ok := m[key]; ok {
				t.Errorf("%s: knob %q leaked at top level: %s", target, key, out)
			}
		}
		if gc, ok := m["generationConfig"].(map[string]any); ok {
			for _, key := range []string{"audioTimestamp", "enableAffectiveDialog", "mediaResolution"} {
				if _, ok := gc[key]; ok {
					t.Errorf("%s: knob %q leaked in generationConfig: %s", target, key, out)
				}
			}
		}
	}
}

// TestR383QCCleanNullAbsentControl 是正向对照：没给旋钮 / 显式 null / 空字符串
// 都不该凭空报丢弃。pre/post 都 PASS。
func TestR383QCCleanNullAbsentControl(t *testing.T) {
	for _, genCfg := range []string{
		`{"temperature":0.7}`, // 无旋钮
		`{"audioTimestamp":null,"enableAffectiveDialog":null,"mediaResolution":null}`, // 显式 null
		`{"mediaResolution":""}`, // 空枚举串
		`{}`,                     // 空 generationConfig
	} {
		req := r383qcDecode(t, r383qcGeminiReq(genCfg))
		if strings.Contains(r383qcNotesJoin(req), "dropped gemini generationConfig") {
			t.Errorf("genCfg=%s: false-positive knob drop note: %#v", genCfg, req.DecodeNotes)
		}
	}
	// 完全无 generationConfig 也不报。
	req := r383qcDecode(t, `{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
	if strings.Contains(r383qcNotesJoin(req), "dropped gemini generationConfig") {
		t.Errorf("no generationConfig: false-positive note: %#v", req.DecodeNotes)
	}
}

// TestR383QCPartialKnobsNote 锁定：只给部分旋钮时注记只点名给了的，不漏不滥。
// pre-fix 缺失 → FAIL。
func TestR383QCPartialKnobsNote(t *testing.T) {
	req := r383qcDecode(t, r383qcGeminiReq(`{"audioTimestamp":true}`))
	joined := r383qcNotesJoin(req)
	if !strings.Contains(joined, "audioTimestamp=true") {
		t.Errorf("partial: audioTimestamp note missing: %#v", req.DecodeNotes)
	}
	if strings.Contains(joined, "enableAffectiveDialog") || strings.Contains(joined, "mediaResolution") {
		t.Errorf("partial: note names absent knobs: %#v", req.DecodeNotes)
	}
}
