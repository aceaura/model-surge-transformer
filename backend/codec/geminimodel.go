package codec

import (
	"strconv"
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// IsGemini3PlusModel 判定模型名是否指向 Gemini 3 及更高主版本
// （gemini-3-pro、gemini-3.1-pro、gemini-3-flash-preview 等）。
// 兼容 google/（OpenRouter）与 models/（Gemini API resource name）前缀。
func IsGemini3PlusModel(model string) bool {
	major, ok := geminiMajorVersion(model)
	return ok && major >= 3
}

// IsGemini4PlusModel 判定模型主版本是否为 Gemini 4 及以上
// （Bifrost isGemini4Plus 同口径：解析 gemini- 后首个数字段 >= 4）。
func IsGemini4PlusModel(model string) bool {
	major, ok := geminiMajorVersion(model)
	return ok && major >= 4
}

func geminiMajorVersion(model string) (int, bool) {
	m := strings.ToLower(strings.TrimSpace(model))
	m = strings.TrimPrefix(m, "google/")
	m = strings.TrimPrefix(m, "models/")
	if !strings.HasPrefix(m, "gemini-") {
		return 0, false
	}
	rest := m[len("gemini-"):]
	i := 0
	for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
		i++
	}
	if i == 0 {
		return 0, false
	}
	major, err := strconv.Atoi(rest[:i])
	return major, err == nil
}

// GeminiJSONToolsConflict 判定请求是否撞上「Gemini 非 3.x 模型不支持
// JSON responseMimeType/responseSchema 与函数工具同发」的组合（R7-C1，
// Bifrost dropJSONResponseFormatWithToolsIfUnsupported 同规）。
// 编码器与诊断共用同一谓词，避免两处判据漂移。
func GeminiJSONToolsConflict(req *ir.Request) bool {
	if req == nil || req.ResponseFormat == nil || IsGemini3PlusModel(req.Model) {
		return false
	}
	for _, t := range req.Tools {
		if t.ServerType == "" {
			return true
		}
	}
	return false
}

// GeminiRejectsPenaltyParams 判定目标 Gemini 模型是否会对 presencePenalty /
// frequencyPenalty / candidateCount 直接返回 HTTP 400。
// Google 官方 Firebase AI Logic model-parameters 文档明确点名：Gemini 4.x、
// Gemini TTS 模型、gemini-3.7-flash、gemini-3.8-flash（即 3.7 起各版本）以及
// 「Starting with gemini-3.7-flash, the request will fail with a 400 error」。
// 未识别或非上述模型 fail-open 返回 false。
func GeminiRejectsPenaltyParams(model string) bool {
	// candidateCount 的 400 边界以 Firebase 文档点名的 3.7+/4.x/TTS 为准。
	return geminiPenaltyGateModel(model, 7)
}

// GeminiRejectsPresenceFrequencyPenalty 判定目标 Gemini 模型是否会对
// presencePenalty / frequencyPenalty 直接返回 HTTP 400。
// Google Cloud content-generation-parameters 文档明确警告：“Custom values for
// frequencyPenalty and presencePenalty aren't supported for Gemini 3.6 Flash and
// later models and return an error if set.”（核对 2026-12-27），比 candidateCount
// 的 3.7 边界低一代，故单独成谓词，避免把 candidateCount 误扩到 3.6。
func GeminiRejectsPresenceFrequencyPenalty(model string) bool {
	return geminiPenaltyGateModel(model, 6)
}

func geminiPenaltyGateModel(model string, minMinor int) bool {
	if IsGemini4PlusModel(model) {
		return true
	}
	m := strings.ToLower(strings.TrimSpace(model))
	m = strings.TrimPrefix(m, "google/")
	m = strings.TrimPrefix(m, "models/")
	if !strings.HasPrefix(m, "gemini-") {
		return false
	}
	if strings.Contains(m, "tts") {
		return true
	}
	if strings.HasPrefix(m, "gemini-3.") {
		rest := m[len("gemini-3."):]
		i := 0
		for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
			i++
		}
		if i > 0 {
			if minor, err := strconv.Atoi(rest[:i]); err == nil && minor >= minMinor {
				return true
			}
		}
	}
	return false
}

// GeminiRejectsSamplingParams 判定目标 Gemini 模型是否会对
// temperature / topP / topK 直接返回 HTTP 400。
// 出处：Firebase AI Logic model-parameters 文档（页面更新 2026-12-08，核对 2026-12-27）
// https://firebase.google.com/docs/ai-logic/model-parameters ：
// “for the Gemini TTS models and the latest Gemini Nano Banana models,
// setting them can cause the request to fail with a 400 error.”
// latest Nano Banana 仅收录快照与 thinking 文档共同确认的最新代精确 model ID
// gemini-nano-banana-3；未核实的 *-image / 更早 Nano Banana 一律 fail-open，
// 绝不用宽泛 image 子串一刀切。
func GeminiRejectsSamplingParams(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	for _, prefix := range []string{"google/", "models/"} {
		m = strings.TrimPrefix(m, prefix)
	}
	if !strings.HasPrefix(m, "gemini-") {
		return false
	}
	if strings.Contains(m, "tts") {
		return true
	}
	return m == "gemini-nano-banana-3"
}

// GeminiIgnoresSamplingParams 判定通用 Gemini 模型是否会在上游静默忽略
// temperature / topP / topK（不报错但采样不生效）。
// 出处：Google Cloud 文档 content-generation-parameters（核对 2026-12-27）
// “For Gemini 3.6 Flash and later models, custom values for token sampling
// parameters (temperature, topP, and topK) aren't supported and are ignored if set.”
// 仅圈定无争议的 Gemini 3.6+ 与 Gemini 4.x 通用模型；TTS / 图像 / Nano Banana 等
// 专用模型与更早 3.x 型号 fail-open（TTS 由 GeminiRejectsSamplingParams 另行拦截）。
func GeminiIgnoresSamplingParams(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	for _, prefix := range []string{"google/", "models/"} {
		m = strings.TrimPrefix(m, prefix)
	}
	if !strings.HasPrefix(m, "gemini-") {
		return false
	}
	for _, special := range []string{"tts", "image", "nano-banana", "audio", "live"} {
		if strings.Contains(m, special) {
			return false
		}
	}
	if IsGemini4PlusModel(m) {
		return true
	}
	if !strings.HasPrefix(m, "gemini-3.") {
		return false
	}
	rest := m[len("gemini-3."):]
	i := 0
	for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
		i++
	}
	if i == 0 {
		return false
	}
	minor, err := strconv.Atoi(rest[:i])
	return err == nil && minor >= 6
}
