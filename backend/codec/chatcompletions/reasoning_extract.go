package chatcompletions

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

func alternateReasoningNote(n int) string {
	return fmt.Sprintf(
		"dropped alternate reasoning field(s) with distinct content in %d message(s): kept higher-priority reasoning source (reasoning_content > reasoning > reasoning_details)", n)
}

// 参考 cliproxy collectOpenAIObjectReasoningTexts 与 bifrost ChatReasoningDetails：
// 聚合商/兼容上游的思考载荷散落在三种字段——reasoning_content（字符串、数组或对象）、
// reasoning（字符串或对象）与 reasoning_details（OpenRouter 风格条目数组，元素可能带
// text / summary / 加密 data）。优先级 reasoning_content > reasoning > reasoning_details。
// 直接给 wireMessage.ReasoningContent 绑 string 会让数组/对象形态整帧 Unmarshal 失败；
// 这里自定义 UnmarshalJSON 统一归一成字符串，出站编码形态（字符串 reasoning_content）不变。

// UnmarshalJSON 解析 wireMessage，并把所有非空思考来源归一进 ReasoningContent。
func (m *wireMessage) UnmarshalJSON(data []byte) error {
	type plain wireMessage
	aux := struct {
		*plain
		RC json.RawMessage `json:"reasoning_content"`
		R  json.RawMessage `json:"reasoning"`
		RD json.RawMessage `json:"reasoning_details"`
	}{plain: (*plain)(m)}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	text, altDropped := mergeChatReasoning(aux.RC, aux.R, aux.RD)
	m.ReasoningContent = text
	m.reasoningAltDropped = altDropped
	return nil
}

// mergeChatReasoning 按优先级取首个非空来源，并报告是否存在被丢弃的异文次要来源。
// 多个网关会同时回显相同正文的 reasoning 与 reasoning_content：内容已被高优先级
// 覆盖（胜者包含败者文本）不算丢弃，只有败者带有胜者未包含的非空白文本才计丢弃。
func mergeChatReasoning(rcRaw, rRaw, rdRaw json.RawMessage) (string, bool) {
	sources := []string{
		reasoningTextFromRaw(rcRaw),
		reasoningTextFromRaw(rRaw),
		reasoningTextFromRaw(rdRaw),
	}
	winnerIdx := -1
	winner := ""
	for i, s := range sources {
		if s != "" {
			winnerIdx = i
			winner = s
			break
		}
	}
	if winnerIdx == -1 {
		return "", false
	}
	altDropped := false
	for i := 0; i < len(sources); i++ {
		if i == winnerIdx {
			continue
		}
		other := strings.TrimSpace(sources[i])
		if other != "" && !strings.Contains(winner, sources[i]) {
			altDropped = true
			break
		}
	}
	return winner, altDropped
}

// reasoningTextFromRaw 支持字符串、字符串/条目数组、以及带 text/thinking/reasoning/summary
// 字段的对象。加密条目（type 含 encrypted 或只有 data 密文）不提取密文进思考正文。
func reasoningTextFromRaw(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	switch trimmed[0] {
	case '"':
		var s string
		if err := json.Unmarshal(trimmed, &s); err == nil {
			return s
		}
		return ""
	case '[':
		var items []json.RawMessage
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return ""
		}
		var sb strings.Builder
		for _, it := range items {
			sb.WriteString(reasoningTextFromRaw(it))
		}
		return sb.String()
	case '{':
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return ""
		}
		var typ string
		if tRaw, ok := obj["type"]; ok {
			_ = json.Unmarshal(tRaw, &typ)
		}
		if strings.Contains(strings.ToLower(typ), "encrypted") {
			return ""
		}
		for _, key := range []string{"text", "thinking", "reasoning_content", "reasoning", "summary", "content"} {
			if vRaw, ok := obj[key]; ok {
				if s := reasoningTextFromRaw(vRaw); s != "" {
					return s
				}
			}
		}
		return ""
	default:
		return ""
	}
}
