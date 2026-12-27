package responses

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
)

// synthLocalID 按 (前缀, 响应作用域, item 序次) 合成确定性局部关联 ID（§20.5.1）。
// 同一输入恒得同一字符串（sha256 前 6 字节小写 hex，总长 <= 20 字符），
// 字符集严格在 [a-z0-9_] 内；不同序次在响应作用域内绝不共享同一 ID。
func synthLocalID(prefix, scope string, ordinal int) string {
	sum := sha256.Sum256([]byte(prefix + "|" + scope + "|" + strconv.Itoa(ordinal)))
	return prefix + hex.EncodeToString(sum[:6])
}

// fillObjectDefaults 给已序列化的 JSON 对象补上缺席（或为 null）的必填键，
// 不覆写已存在的非 null 值。fallbackIDPrefix 非空时同时保证 id 为非空字符串：
// 缺 id 或 id 为空串时以原对象字节哈希派生确定性局部 ID（兜底路径）。
func fillObjectDefaults(data []byte, defaults map[string]any, fallbackIDPrefix string) ([]byte, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(data, &obj); err != nil {
		return nil, err
	}
	changed := false
	for key, val := range defaults {
		if v, ok := obj[key]; ok && string(v) != "null" {
			continue
		}
		enc, err := json.Marshal(val)
		if err != nil {
			return nil, err
		}
		obj[key] = enc
		changed = true
	}
	if fallbackIDPrefix != "" {
		needID := true
		if v, ok := obj["id"]; ok {
			var s string
			if json.Unmarshal(v, &s) == nil && s != "" {
				needID = false
			}
		}
		if needID {
			sum := sha256.Sum256(data)
			obj["id"], _ = json.Marshal(fallbackIDPrefix + hex.EncodeToString(sum[:6]))
			changed = true
		}
	}
	if !changed {
		return data, nil
	}
	return json.Marshal(obj)
}

// MarshalJSON 保证 ResponseUsage 的官方 required 结构完整：五个顶层键
// 与两个 details 对象（含内层 cached_tokens/cache_write_tokens/reasoning_tokens）
// 恒在且为整数，绝不写出 usage:{} 或 null details 让官方 SDK 校验失败。
func (u wireUsage) MarshalJSON() ([]byte, error) {
	type inputDetails struct {
		CachedTokens     int64 `json:"cached_tokens"`
		CacheWriteTokens int64 `json:"cache_write_tokens"`
	}
	type outputDetails struct {
		ReasoningTokens int64 `json:"reasoning_tokens"`
	}
	type payload struct {
		InputTokens         int64         `json:"input_tokens"`
		InputTokensDetails  inputDetails  `json:"input_tokens_details"`
		OutputTokens        int64         `json:"output_tokens"`
		OutputTokensDetails outputDetails `json:"output_tokens_details"`
		TotalTokens         int64         `json:"total_tokens"`
	}
	p := payload{InputTokens: u.InputTokens, OutputTokens: u.OutputTokens, TotalTokens: u.TotalTokens}
	if p.TotalTokens == 0 {
		p.TotalTokens = u.InputTokens + u.OutputTokens
	}
	if u.InputTokensDetails != nil {
		p.InputTokensDetails.CachedTokens = u.InputTokensDetails.CachedTokens
		p.InputTokensDetails.CacheWriteTokens = u.InputTokensDetails.CacheWriteTokens
	}
	if u.OutputTokensDetails != nil {
		p.OutputTokensDetails.ReasoningTokens = u.OutputTokensDetails.ReasoningTokens
	}
	return json.Marshal(p)
}

// MarshalJSON 保证 Response 对象官方 required 键齐全：id/object/created_at/
// model/output/parallel_tool_calls/tool_choice/tools。output、tools 恒为数组
// （空写 []，绝不写 null），tool_choice 默认 "auto"，parallel_tool_calls 默认 true。
// 三项回执（prompt_cache_diagnostics/moderation/metadata）与 completed_at 仍走
// 原字段 omitempty，不在此补齐（TestR110WireResponseOmemptypresent 守卫）。
func (r wireResponse) MarshalJSON() ([]byte, error) {
	type plain wireResponse
	data, err := json.Marshal(plain(r))
	if err != nil {
		return nil, err
	}
	parallel := true
	defaults := map[string]any{
		"object":              "response",
		"output":              []wireRespItem{},
		"parallel_tool_calls": &parallel,
		"tool_choice":         "auto",
		"tools":               []any{},
		"created_at":          r.CreatedAt,
	}
	if r.ID == "" {
		defaults["id"] = "resp_unknown"
	}
	// model 空串时 plain 被 omitempty 省略，也须补写空串键。
	defaults["model"] = r.Model
	if r.Object != "" {
		defaults["object"] = r.Object
	}
	return fillObjectDefaults(data, defaults, "")
}

// requiredValueFields 声明非序号类、值为合法零值也必须写出的流事件必填键。
// 值是可直接写回 JSON 字面量：空字符串、空数组。
var requiredValueFields = map[string]map[string]string{
	evContentPartAdded:          {"item_id": `""`},
	evContentPartDone:           {"item_id": `""`},
	evOutputTextDelta:           {"item_id": `""`, "delta": `""`, "logprobs": `[]`},
	evOutputTextDone:            {"item_id": `""`, "text": `""`, "logprobs": `[]`},
	evOutputTextAnnotationAdded: {"item_id": `""`},
	evRefusalDelta:              {"item_id": `""`, "delta": `""`},
	evRefusalDone:               {"item_id": `""`, "refusal": `""`},
	evFunctionArgsDelta:         {"item_id": `""`, "delta": `""`},
	evFunctionArgsDone:          {"item_id": `""`, "arguments": `""`},
	evCustomToolInputDelta:      {"item_id": `""`, "delta": `""`},
	evCustomToolInputDone:       {"item_id": `""`, "input": `""`},
	evReasoningSummaryText:      {"item_id": `""`, "delta": `""`},
	evReasoningSummaryTextDone:  {"item_id": `""`, "text": `""`},
	evReasoningSummaryPartAdded: {"item_id": `""`},
	evReasoningSummaryPartDone:  {"item_id": `""`},
	evReasoningTextDelta:        {"item_id": `""`, "delta": `""`},
	evReasoningTextDone:         {"item_id": `""`, "text": `""`},
}
