package responses

import (
	"regexp"
	"strings"
)

// degenerateCallIDRe 匹配部分兼容实现（如 Bedrock Mantle）按序号生成的
// call_id（call_0、call_1……），这类 id 每个响应重新计数，跨轮会撞号。
var degenerateCallIDRe = regexp.MustCompile(`^call_\d+$`)

func isDegenerateCallID(s string) bool { return degenerateCallIDRe.MatchString(s) }

// resolveToolCallID 选工具调用对外暴露的配对 id：优先非退化 call_id，
// 退化或缺失时回退到条目 id（fc_…/ctc_…，跨轮唯一）。
func resolveToolCallID(callID, itemID string) string {
	if callID != "" && !isDegenerateCallID(callID) {
		return callID
	}
	if itemID != "" {
		return itemID
	}
	return callID
}

// resolveToolOutputCallID 为工具结果选配对 id：优先沿用调用侧解析结果。
// 结果条目自身的 id 是 output 条目 id（fc_… 或自定义 id），不能优先于
// 调用解析出的 call_id，否则 OpenAI 官方回的 fc_… 条目 id 会把配对拆散。
//
// callItemIDs 按原始（退化/空）call_id 维护 FIFO 队列而非单值：退化 id
// （call_0/call_1……）每个响应重新计数，多轮历史回传里同一个 call_0 会出现在
// 多个回合。单值首写命中会让第二回合的结果错绑到第一回合的调用上——调用侧
// 已按各自条目 id 区分开，结果侧却仍指向首个调用，参数与结果就此对错位。
// 调用与结果按出现顺序一一对应，故按 FIFO 逐个弹出配对。
func resolveToolOutputCallID(callID, itemID string, callItemIDs map[string][]string) string {
	if callID != "" && !isDegenerateCallID(callID) {
		return callID
	}
	if q := callItemIDs[callID]; len(q) > 0 {
		id := q[0]
		callItemIDs[callID] = q[1:]
		return id
	}
	if itemID != "" {
		return itemID
	}
	return callID
}

// validResponsesItemIDPrefix 判条目 id 是否满足 OpenAI 的输入前缀约束：
// function_call 的 id 必须以 fc 开头，custom_tool_call 以 ctc 开头。
func validResponsesItemIDPrefix(itemID string, custom bool) bool {
	if custom {
		return strings.HasPrefix(itemID, "ctc")
	}
	return strings.HasPrefix(itemID, "fc")
}

// outboundItemID 在 wire 层兜底剔除前缀不合法的条目 id：id 在输入上可选，
// 丢弃它不影响 call_id 配对；带着错前缀发出去会被 OpenAI 拒收。
func outboundItemID(itemID string, custom bool) string {
	if itemID != "" && !validResponsesItemIDPrefix(itemID, custom) {
		return ""
	}
	return itemID
}

const noteToolCallIDFallback = "rewrote tool call id (replaced degenerate or missing responses call_id with item id so tool calls and results pair without cross-turn collisions)"
