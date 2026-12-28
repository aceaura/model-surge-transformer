package chatcompletions

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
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
	m.reasoningEncrypted, m.reasoningSignature, m.reasoningResponsesEncrypted = reasoningArtifactsFromRD(aux.RD, m.ReasoningContent)
	m.reasoningSignedDetails = signedReasoningDetailsFromRD(aux.RD, m.ReasoningContent)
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

// reasoningArtifactsFromRD 从 reasoning_details 数组旁路提取推理凭据，
// 不进合并正文（保持 R62 文本优先级与 joinThinking 结果不变）。
// Anthropic 形态的 encrypted data 进 encrypted；gAAAA 前缀是 OpenAI Responses
// 密文，绝不冒标为 Anthropic redacted_thinking / signature，而是单独进
// responsesEncrypted，按 responses 族签名还原（同族出站回放 encrypted_content，
// 异族出站由 ForeignSignature 剥离并留注记），此前被静默丢弃。
func reasoningArtifactsFromRD(rdRaw json.RawMessage, mergedText string) (encrypted []string, matchedSig string, responsesEncrypted []string) {
	trimmed := bytes.TrimSpace(rdRaw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, "", nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return nil, "", nil
	}
	type sigEntry struct{ text, sig string }
	var sigs []sigEntry
	for _, raw := range items {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
			continue
		}
		var typ, data, text, sig string
		if r, ok := obj["type"]; ok {
			_ = json.Unmarshal(r, &typ)
		}
		if r, ok := obj["data"]; ok {
			_ = json.Unmarshal(r, &data)
		}
		if r, ok := obj["text"]; ok {
			_ = json.Unmarshal(r, &text)
		}
		if r, ok := obj["signature"]; ok {
			_ = json.Unmarshal(r, &sig)
		}
		if strings.Contains(strings.ToLower(typ), "encrypted") && data != "" {
			if strings.HasPrefix(data, "gAAAA") {
				responsesEncrypted = append(responsesEncrypted, data)
			} else {
				encrypted = append(encrypted, data)
			}
			continue
		}
		if sig != "" && isAnthropicThinkingSignature(sig) {
			sigs = append(sigs, sigEntry{text: text, sig: sig})
		}
	}
	if len(sigs) == 1 {
		// 仅当签名所属正文与最终保留的合并思考正文一致（或无正文的纯签名块）时绑定，
		// 避免把别段文字的签名错贴到更高优先级的 reasoning_content 上。
		if (mergedText != "" && sigs[0].text == mergedText) || (mergedText == "" && sigs[0].text == "") {
			matchedSig = sigs[0].sig
		}
	}
	return encrypted, matchedSig, responsesEncrypted
}

func isAnthropicThinkingSignature(sig string) bool {
	if strings.HasPrefix(sig, "gAAAA") {
		return false
	}
	return !codec.ForeignSignature(&ir.Thinking{Signature: sig, SignatureFrom: codec.ProtocolAnthropic}, codec.ProtocolAnthropic)
}

type signedReasoningDetail struct{ text, sig string }

// signedReasoningDetailsFromRD 提取多段各自带 Anthropic 签名的思考块。
// 保守门控：至少两段签名条目、全部签名校验通过、且各段 text 按序拼接恰好等于
// 合并后的 ReasoningContent（保证 reasoning_details 正文就是胜出正文，没有更高优先级
// 的 reasoning_content / reasoning 覆盖，也没有混入未配签名的额外正文或摘要）。
// 不满足任一条件返回 nil，走原有单块合并路径。
func signedReasoningDetailsFromRD(rdRaw json.RawMessage, mergedText string) []signedReasoningDetail {
	if mergedText == "" {
		return nil
	}
	trimmed := bytes.TrimSpace(rdRaw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return nil
	}
	var out []signedReasoningDetail
	var joined strings.Builder
	for _, raw := range items {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
			return nil
		}
		var typ, text, sig string
		if r, ok := obj["type"]; ok {
			_ = json.Unmarshal(r, &typ)
		}
		if strings.Contains(strings.ToLower(typ), "encrypted") {
			continue
		}
		if r, ok := obj["text"]; ok {
			_ = json.Unmarshal(r, &text)
		}
		if r, ok := obj["signature"]; ok {
			_ = json.Unmarshal(r, &sig)
		}
		if text == "" && sig == "" {
			continue
		}
		if text == "" || sig == "" || !isAnthropicThinkingSignature(sig) {
			return nil
		}
		out = append(out, signedReasoningDetail{text: text, sig: sig})
		joined.WriteString(text)
	}
	if len(out) < 2 || joined.String() != mergedText {
		return nil
	}
	return out
}

// chatThinkingBlocks 把消息的思考凭据与合并思考正文转成 IR 思考块序列：
// redacted_thinking 在前，responses 族加密推理凭据（gAAAA）紧随其后，
// 签名/正文思考块最后，调用方统一放在正文与工具块之前。
func chatThinkingBlocks(m *wireMessage) []ir.Block {
	var out []ir.Block
	for _, data := range m.reasoningEncrypted {
		out = append(out, ir.Block{Type: ir.BlockThinking, Thinking: &ir.Thinking{
			Redacted: true, RedactedData: data, SignatureFrom: codec.ProtocolAnthropic,
		}})
	}
	// OpenAI Responses 密文（gAAAA）按 responses 族签名还原成纯签名思考块：
	// responses 出站同族回放 encrypted_content（summary 空占位），anthropic /
	// gemini / chat 出站由 ForeignSignature / sigDropReason 剥离并留注记，
	// 绝不冒标为 Anthropic redacted_thinking。此前整段静默蒸发，多轮推理链断裂。
	for _, data := range m.reasoningResponsesEncrypted {
		out = append(out, ir.Block{Type: ir.BlockThinking, Thinking: &ir.Thinking{
			Signature: data, SignatureFrom: codec.ProtocolResponses,
		}})
	}
	if len(m.reasoningSignedDetails) >= 2 {
		for _, d := range m.reasoningSignedDetails {
			out = append(out, ir.Block{Type: ir.BlockThinking, Thinking: &ir.Thinking{
				Text: d.text, Signature: d.sig, SignatureFrom: codec.ProtocolAnthropic,
			}})
		}
		return out
	}
	if m.ReasoningContent != "" {
		th := &ir.Thinking{Text: m.ReasoningContent, SignatureFrom: Name}
		if m.reasoningSignature != "" {
			th.Signature = m.reasoningSignature
			th.SignatureFrom = codec.ProtocolAnthropic
		}
		out = append(out, ir.Block{Type: ir.BlockThinking, Thinking: th})
	} else if m.reasoningSignature != "" {
		out = append(out, ir.Block{Type: ir.BlockThinking, Thinking: &ir.Thinking{
			Signature: m.reasoningSignature, SignatureFrom: codec.ProtocolAnthropic,
		}})
	}
	return out
}
