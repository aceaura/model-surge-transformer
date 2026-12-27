package codec

import (
	"fmt"
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// geminiRejectsModelTurnPrefill 对应官方 Firebase AI Logic 文档列出的
// 不支持模型轮预填的模型集合（gemini-3.x-flash 但排除 gemini-3.5-flash）。
// 未知模型名一律 fail-open（false）。
func geminiRejectsModelTurnPrefill(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	m = strings.TrimPrefix(m, "google/")
	m = strings.TrimPrefix(m, "models/")
	switch m {
	case "gemini-helium", "gemini-4-hydrogen", "gemini-4-neon",
		"gemini-4-argon", "gemini-4-carbon", "gemini-3.5-flash-lite":
		return true
	}
	// gemini-3.<minor>-flash（除 gemini-3.5-flash 外），兼容 -YYYYMMDD 日期后缀。
	if !strings.HasPrefix(m, "gemini-3.") {
		return false
	}
	rest := strings.TrimPrefix(m, "gemini-3.")
	dash := strings.IndexByte(rest, '-')
	if dash <= 0 {
		return false
	}
	minor := rest[:dash]
	for i := 0; i < len(minor); i++ {
		if minor[i] < '0' || minor[i] > '9' {
			return false
		}
	}
	majorMinor := "gemini-3." + minor + "-flash"
	tail := strings.TrimPrefix(m, majorMinor)
	if tail != "" {
		if len(tail) != 9 || tail[0] != '-' {
			return false
		}
		for i := 1; i < len(tail); i++ {
			if tail[i] < '0' || tail[i] > '9' {
				return false
			}
		}
	}
	return majorMinor != "gemini-3.5-flash"
}

// shapeGeminiAssistantPrefillGate 移除不支持预填模型末尾的连续 assistant 轮。
func shapeGeminiAssistantPrefillGate(req *ir.Request, c *noteCollector) {
	if !geminiRejectsModelTurnPrefill(req.Model) || len(req.Messages) == 0 {
		return
	}
	trimmed := len(req.Messages)
	for trimmed > 0 && req.Messages[trimmed-1].Role == ir.RoleAssistant {
		trimmed--
	}
	if trimmed == len(req.Messages) {
		return
	}
	dropped := len(req.Messages) - trimmed
	req.Messages = req.Messages[:trimmed]
	ensureNonEmptyMessages(req, c) // 极端全 assistant 历史删空时补最小 user 轮
	c.drop("assistant prefill", fmt.Sprintf(
		"model %s does not support prefilling model turns (HTTP 400 on trailing model turn), trimmed %d trailing assistant message(s) so the request is accepted",
		req.Model, dropped))
}
