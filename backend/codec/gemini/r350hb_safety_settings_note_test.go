package gemini

// Placement: backend/codec/gemini/r350hb_safety_settings_note_test.go
// Package: gemini
//
// R350 W32 Lane B：gemini 入站请求的 safetySettings（含 protojson snake_case
// safety_settings）在 inboundGenerateReq 上没有槽位，json.Unmarshal 静默吞掉，
// DecodeNotes 无任何注记——客户端显式设置的按类别阻断阈值（如 BLOCK_NONE/OFF
// 放行医学内容、BLOCK_LOW_AND_ABOVE 收紧）静默落空，与同函数里 cachedContent
// 无槽位必报 drop 注记的纪律不对称。以下钉住：入站收下并按类别=阈值报出丢弃；
// camelCase 优先于 snake_case；对照组钉住无 safetySettings 不误报、cachedContent
// 注记不受影响。

import (
	"strings"
	"testing"
)

func r350hbNoteHas(notes []string, sub string) bool {
	for _, n := range notes {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

// camelCase safetySettings：两个类别的阈值都要在注记里可核对。
func TestR350HBSafetySettingsDropNote(t *testing.T) {
	body := []byte(`{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],` +
		`"safetySettings":[` +
		`{"category":"HARM_CATEGORY_HARASSMENT","threshold":"BLOCK_NONE"},` +
		`{"category":"HARM_CATEGORY_HATE_SPEECH","threshold":"OFF"}` +
		`]}`)
	req, err := DecodeRequest(body)
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	if !r350hbNoteHas(req.DecodeNotes, "dropped safetySettings from gemini request") {
		t.Fatalf("safetySettings 静默丢弃无注记：%v", req.DecodeNotes)
	}
	if !r350hbNoteHas(req.DecodeNotes, "HARM_CATEGORY_HARASSMENT=BLOCK_NONE") ||
		!r350hbNoteHas(req.DecodeNotes, "HARM_CATEGORY_HATE_SPEECH=OFF") {
		t.Errorf("注记没带全类别=阈值：%v", req.DecodeNotes)
	}
}

// protojson snake_case 别名 safety_settings 同样收下报出（条目内 category 键 camel/snake 同名）。
func TestR350HBSafetySettingsSnakeAlias(t *testing.T) {
	body := []byte(`{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],` +
		`"safety_settings":[` +
		`{"category":"HARM_CATEGORY_DANGEROUS_CONTENT","threshold":"BLOCK_ONLY_HIGH"}` +
		`]}`)
	req, err := DecodeRequest(body)
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	if !r350hbNoteHas(req.DecodeNotes, "dropped safetySettings from gemini request") ||
		!r350hbNoteHas(req.DecodeNotes, "HARM_CATEGORY_DANGEROUS_CONTENT=BLOCK_ONLY_HIGH") {
		t.Errorf("snake_case safety_settings 没被收下报出：%v", req.DecodeNotes)
	}
}

// camelCase 与 snake_case 并存时 camelCase 优先（与 toolConfig 等既有别名同规）。
func TestR350HBSafetySettingsCamelWins(t *testing.T) {
	body := []byte(`{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],` +
		`"safetySettings":[{"category":"HARM_CATEGORY_HARASSMENT","threshold":"BLOCK_NONE"}],` +
		`"safety_settings":[{"category":"HARM_CATEGORY_HARASSMENT","threshold":"BLOCK_LOW_AND_ABOVE"}]}`)
	req, err := DecodeRequest(body)
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	if !r350hbNoteHas(req.DecodeNotes, "HARM_CATEGORY_HARASSMENT=BLOCK_NONE") {
		t.Errorf("camelCase 阈值没优先：%v", req.DecodeNotes)
	}
	if r350hbNoteHas(req.DecodeNotes, "BLOCK_LOW_AND_ABOVE") {
		t.Errorf("snake_case 阈值不该盖过 camelCase：%v", req.DecodeNotes)
	}
}

// 对照：无 safetySettings 的请求不误报。
func TestR350HBNoSafetySettingsNoNote(t *testing.T) {
	body := []byte(`{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
	req, err := DecodeRequest(body)
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	if r350hbNoteHas(req.DecodeNotes, "safetySettings") {
		t.Errorf("无 safetySettings 被误报：%v", req.DecodeNotes)
	}
}

// 对照：cachedContent 的既有丢弃注记不受影响。
func TestR350HBCachedContentNoteUnaffected(t *testing.T) {
	body := []byte(`{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],` +
		`"cachedContent":"cachedContents/abc123"}`)
	req, err := DecodeRequest(body)
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	if !r350hbNoteHas(req.DecodeNotes, "dropped cachedContent") {
		t.Errorf("cachedContent 既有注记丢了：%v", req.DecodeNotes)
	}
}
