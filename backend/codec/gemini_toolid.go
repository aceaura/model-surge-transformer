package codec

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// geminiVersionRe 匹配 Gemini 模型名中的主代次，如 gemini-2.5-pro / gemini-3-pro-preview。
var geminiVersionRe = regexp.MustCompile(`(?:^|[^a-z0-9])gemini-([0-9]+)`)

// GeminiSupportsFunctionCallID 报告目标 Gemini 模型是否接受 functionCall.id /
// functionResponse.id（R9-08，与 LiteLLM gemini_supports_function_call_id 对齐）。
//
// Gemini 3+ 才支持工具调用 id 字段；Gemini 1.x/2.x 发送 id 会回 400。
// 无版本号的旧别名（gemini-pro / gemini-flash / gemini-exp）按 3 之前处理。
// 非 gemini 命名的自定义模型/微调端点（如测试占位 "m"）不贸然剥 id，保持原行为。
func GeminiSupportsFunctionCallID(model string) bool {
	m := strings.ToLower(model)
	if match := geminiVersionRe.FindStringSubmatch(m); match != nil {
		major, err := strconv.Atoi(match[1])
		return err == nil && major >= 3
	}
	return !strings.Contains(m, "gemini-")
}

// GeminiToolIDOmissionNote 在因代际省略非合成工具 id 时给出无损注记。
//
// Gemini 原生按 name 配对 functionCall 与 functionResponse（见 ToolIDOptional），
// 省略 id 不破坏配对，因此报 rewrote（loss=false）而不是有损丢弃。
func GeminiToolIDOmissionNote(req *ir.Request) string {
	if req == nil || GeminiSupportsFunctionCallID(req.Model) {
		return ""
	}
	for _, m := range req.Messages {
		for _, b := range m.Content {
			var id string
			if b.Type == ir.BlockToolUse && b.ToolUse != nil {
				id = b.ToolUse.ID
			} else if b.Type == ir.BlockToolResult && b.ToolResult != nil {
				id = b.ToolResult.ToolUseID
			}
			if id != "" && !IsSynthToolID(id) {
				return fmt.Sprintf(
					"rewrote tool call id (gemini cannot express it: %s only accepts functionCall.id/functionResponse.id on Gemini 3+, omitted both symmetrically and paired by name)",
					req.Model)
			}
		}
	}
	return ""
}
