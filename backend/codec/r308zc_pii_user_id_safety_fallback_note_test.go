// Placement: backend/codec/r308zc_pii_user_id_safety_fallback_note_test.go
// Package clause: package codec_test
//
// Lane C（R308-W18）：PII 形态 user_id 回退 safety_identifier 时误报后者被丢。
//
// Anthropic metadata.user_id 只收不透明标识（UUID/哈希等），邮箱/电话形态会被
// SanitizeAnthropicUserID 消毒省略；编码器随后回退到 safety_identifier（见
// anthropic.EncodeRequest），此时 safety_identifier 实际落到 wire。但 DescribeLossy
// 此前按「原始 user_id 非空」判占槽，仍报 dropped safety_identifier——诊断说丢而
// 编码器实际发了出去（假阳性）。修复改为按消毒后的 user_id 判占槽。
//
// 运行包：go test ./codec -run TestR308ZC
// 修复前：TestR308ZCAnthropicPIIUserIDFallbackNoFalseSafetyDrop 与
// TestR308ZCAnthropicPhoneUserIDFallbackNoFalseSafetyDrop 因运行时断言失败 FAIL；
// 其余对照 PASS。修复后全部 PASS。
package codec_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// r308zcEncode 走 anthropic EncodeRequestLossy，返回 wire 上的 metadata.user_id、
// 有损注记，并校验 EncodeRequest 与 EncodeRequestLossy 出站字节一致。
func r308zcEncode(t *testing.T, metadata map[string]string, safetyID string) (string, []string) {
	t.Helper()
	oc, ok := codec.Outbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("anthropic outbound missing")
	}
	req := &ir.Request{
		Model:            "claude-sonnet-4-6",
		MaxTokens:        64,
		Metadata:         metadata,
		SafetyIdentifier: safetyID,
		Messages:         []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
	}
	le, ok := oc.(codec.LossyEncoder)
	if !ok {
		t.Fatal("anthropic outbound is not LossyEncoder")
	}
	body, notes, err := le.EncodeRequestLossy(req)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := oc.EncodeRequest(req)
	if err != nil || !bytes.Equal(plain, body) {
		t.Fatalf("EncodeRequest != EncodeRequestLossy: err=%v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	uid := ""
	if md, ok := m["metadata"].(map[string]any); ok {
		uid, _ = md["user_id"].(string)
	}
	return uid, notes
}

func r308zcHas(notes []string, frag string) bool {
	for _, n := range notes {
		if strings.Contains(n, frag) {
			return true
		}
	}
	return false
}

// TestR308ZCAnthropicPIIUserIDFallbackNoFalseSafetyDrop 是核心失败断言：邮箱形态
// user_id 被消毒省略、safety_identifier 回退送达 wire，不应再报 dropped
// safety_identifier（修复前假阳性 FAIL；修复后 PASS）。PII user_id 仍如实报丢。
func TestR308ZCAnthropicPIIUserIDFallbackNoFalseSafetyDrop(t *testing.T) {
	uid, notes := r308zcEncode(t, map[string]string{"user_id": "alice@example.com"}, "si-opaque-42")
	if uid != "si-opaque-42" {
		t.Errorf("safety_identifier 回退应落到 wire，got %q", uid)
	}
	if !r308zcHas(notes, "dropped metadata.user_id") {
		t.Errorf("PII user_id 应如实报丢: %v", notes)
	}
	if r308zcHas(notes, "dropped safety_identifier") {
		t.Errorf("假阳性：safety_identifier 已回退送达却报被丢; notes=%v", notes)
	}
}

// TestR308ZCAnthropicPhoneUserIDFallbackNoFalseSafetyDrop 是电话形态同款失败断言。
func TestR308ZCAnthropicPhoneUserIDFallbackNoFalseSafetyDrop(t *testing.T) {
	uid, notes := r308zcEncode(t, map[string]string{"user_id": "+1 (415) 555-2671"}, "si-hash-7")
	if uid != "si-hash-7" {
		t.Errorf("电话 user_id 回退应落到 wire，got %q", uid)
	}
	if r308zcHas(notes, "dropped safety_identifier") {
		t.Errorf("假阳性：电话回退场景 safety_identifier 送达却报被丢; notes=%v", notes)
	}
}

// TestR308ZCAnthropicOpaqueUserIDWinsReportsSafetyDrop 是对照：不透明 user_id 真正
// 占槽，safety_identifier 被挤掉，修复前后都如实报丢（PASS）。
func TestR308ZCAnthropicOpaqueUserIDWinsReportsSafetyDrop(t *testing.T) {
	uid, notes := r308zcEncode(t, map[string]string{"user_id": "u-opaque-1"}, "si-other-9")
	if uid != "u-opaque-1" {
		t.Errorf("不透明 user_id 应优先，got %q", uid)
	}
	if !r308zcHas(notes, "dropped safety_identifier") {
		t.Errorf("占槽丢弃应如实报出: %v", notes)
	}
}

// TestR308ZCAnthropicSafetyOnlyNoDrop 是对照：只有 safety_identifier、无 user_id，
// 映进 metadata.user_id，修复前后都不报丢（PASS）。
func TestR308ZCAnthropicSafetyOnlyNoDrop(t *testing.T) {
	uid, notes := r308zcEncode(t, nil, "si-solo-3")
	if uid != "si-solo-3" {
		t.Errorf("仅 safety_identifier 应映进 user_id，got %q", uid)
	}
	if r308zcHas(notes, "dropped safety_identifier") {
		t.Errorf("仅 safety_identifier 不应报丢: %v", notes)
	}
}
