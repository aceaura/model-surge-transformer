package chatcompletions

import (
	"encoding/json"
	"fmt"
)

// chatPromptCacheOptions 把 prompt_cache_options 收敛到官方 Chat 版 TypedDict
// 仅有的两个键（mode、ttl）：Responses 版的 prewarm、comparison_response_id
// 等键不属于 Chat 的 prompt_cache_options，原样塞过去会被上游按未定义参数拒绝。
// mode 与 ttl 的值逐字保留（不擅自改写 ttl 档位），非对象原文不碰。
func filterChatPromptCacheOptions(raw json.RawMessage) (out json.RawMessage, dropped int) {
	if len(raw) == 0 || string(raw) == "null" {
		return raw, 0
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return raw, 0
	}
	kept := make(map[string]json.RawMessage, 2)
	for k, v := range obj {
		if k == "mode" || k == "ttl" {
			kept[k] = v
		} else {
			dropped++
		}
	}
	if len(kept) == 0 {
		return nil, dropped
	}
	b, err := json.Marshal(kept)
	if err != nil {
		return raw, 0
	}
	return b, dropped
}

// promptCacheOptionsSubkeyNote 只在确实剥掉额外子键时报告（不回显子键值，
// comparison_response_id 属于响应标识）。纯 mode/ttl 不产注记。
func promptCacheOptionsSubkeyNote(raw json.RawMessage) string {
	_, dropped := filterChatPromptCacheOptions(raw)
	if dropped == 0 {
		return ""
	}
	return fmt.Sprintf("dropped prompt_cache_options (%s cannot express it: only mode and ttl subkeys are accepted; %d other subkey(s) omitted)", Name, dropped)
}
