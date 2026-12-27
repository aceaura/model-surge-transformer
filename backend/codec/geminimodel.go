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
	m := strings.ToLower(strings.TrimSpace(model))
	m = strings.TrimPrefix(m, "google/")
	m = strings.TrimPrefix(m, "models/")
	if !strings.HasPrefix(m, "gemini-") {
		return false
	}
	rest := m[len("gemini-"):]
	i := 0
	for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
		i++
	}
	if i == 0 {
		return false
	}
	major, err := strconv.Atoi(rest[:i])
	return err == nil && major >= 3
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
