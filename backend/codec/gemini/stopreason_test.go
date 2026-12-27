package gemini

import (
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestConvertFinishReasonCoversFullEnumeration(t *testing.T) {
	cases := map[string]ir.StopReason{
		"STOP":       ir.StopEndTurn,
		"MAX_TOKENS": ir.StopMaxTokens,
		// 精确 8 个内容安全拦截枚举。
		"SAFETY":                   ir.StopContentFilter,
		"RECITATION":               ir.StopContentFilter,
		"BLOCKLIST":                ir.StopContentFilter,
		"PROHIBITED_CONTENT":       ir.StopContentFilter,
		"SPII":                     ir.StopContentFilter,
		"IMAGE_SAFETY":             ir.StopContentFilter,
		"IMAGE_PROHIBITED_CONTENT": ir.StopContentFilter,
		"IMAGE_RECITATION":         ir.StopContentFilter,
		// 非安全拦截类：映普通非安全停因，不伪装成内容审查。
		"OTHER":                     ir.StopEndTurn,
		"MALFORMED_FUNCTION_CALL":   ir.StopEndTurn,
		"MALFORMED_RESPONSE":        ir.StopEndTurn,
		"LANGUAGE":                  ir.StopEndTurn,
		"IMAGE_OTHER":               ir.StopEndTurn,
		"NO_IMAGE":                  ir.StopEndTurn,
		"UNEXPECTED_TOOL_CALL":      ir.StopEndTurn,
		"FINISH_REASON_UNSPECIFIED": "",
		"":                          "",
		// 未识别的新枚举同样不折成 content_filter。
		"SOME_FUTURE_REASON": ir.StopEndTurn,
	}
	for in, want := range cases {
		if got := convertFinishReason(in); got != want {
			t.Errorf("convertFinishReason(%q) = %q, want %q", in, got, want)
		}
	}
}
