package anthropic

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// DecodeRequest 把 /v1/messages 请求体解成 IR。
func DecodeRequest(body []byte) (*ir.Request, error) {
	var w wireRequest
	if err := json.Unmarshal(body, &w); err != nil {
		return nil, ir.NewError(ir.ErrInvalidRequest, 400, "invalid_request_error",
			fmt.Sprintf("malformed request body: %v", err))
	}
	if w.Model == "" {
		return nil, ir.NewError(ir.ErrInvalidRequest, 400, "invalid_request_error", "model is required")
	}

	out := &ir.Request{
		Model:         w.Model,
		MaxTokens:     w.MaxTokens,
		Temperature:   w.Temperature,
		TopP:          w.TopP,
		TopK:          w.TopK,
		StopSequences: w.StopSequences,
		Stream:        w.Stream,
	}

	system, err := decodeContent(w.System)
	if err != nil {
		return nil, wrapField("system", err)
	}
	out.System = system

	for i, m := range w.Messages {
		// 角色白名单：anthropic 的 message 只有 user/assistant（system 是顶层
		// 独立字段，已在上面单独解）。此前任意字符串都被 ir.Role(m.Role) 原样
		// 收进 IR：转到 gemini 时 roleFor 把非 assistant 一律映射成 user，语义被
		// 悄悄改写却既不报错也无注记。与 chat/responses 解码器同口径，畸形角色
		// 直接 400，而不是静默兜底成某个默认角色。
		role := ir.Role(m.Role)
		if role != ir.RoleUser && role != ir.RoleAssistant {
			return nil, ir.NewError(ir.ErrInvalidRequest, 400, "invalid_request_error",
				fmt.Sprintf("messages[%d]: unknown role %q", i, m.Role))
		}
		content, err := decodeContent(m.Content)
		if err != nil {
			return nil, wrapField(fmt.Sprintf("messages[%d].content", i), err)
		}
		out.Messages = append(out.Messages, ir.Message{
			Role:    role,
			Content: content,
		})
	}

	// 服务端工具定义再留一份原文：computer 的 display_*、web_fetch 的
	// max_content_tokens 等未建模声明参数，同族回写时靠 ServerRaw 整块保真。
	// 主结构已校验通过，这一遍只按位取原文，解析失败保持 nil 即可。
	var rawTools struct {
		Tools []json.RawMessage `json:"tools"`
	}
	_ = json.Unmarshal(body, &rawTools)
	for i, t := range w.Tools {
		tool := ir.Tool{
			Name:        t.Name,
			Description: t.Description,
			Schema:      string(t.InputSchema),
			Strict:      t.Strict,
			// 2026 修饰四维原样进 IR（服务端工具上也照收——出站按目标能力取舍）。
			DeferLoading:        t.DeferLoading,
			EagerInputStreaming: t.EagerInputStreaming,
			InputExamples:       t.InputExamples,
			AllowedCallers:      t.AllowedCallers,
		}
		if t.CacheControl != nil {
			tool.CacheCtl = t.CacheControl.Type
			tool.CacheTTL = t.CacheControl.TTL
		}
		// custom 是函数工具的显式写法，与省略同义，不当服务端工具记。
		if t.Type != "" && t.Type != "custom" {
			tool.ServerType = t.Type
			// 原文只随服务端工具走：函数工具的同族往返由逐字段建模全量
			// 覆盖，吃原文通道反而会把客户端没给的键凭空带上。
			if i < len(rawTools.Tools) {
				tool.ServerRaw = rawTools.Tools[i]
			}
			// 声明参数同时收成结构化视图：原文是不透明字节，观测面与
			// 内部构造路径要的是可寻址的字段。
			tool.ServerParams = serverParamsOf(t)
		}
		out.Tools = append(out.Tools, tool)
	}
	toolChoice, err := decodeToolChoice(w.ToolChoice)
	if err != nil {
		return nil, wrapField("tool_choice", err)
	}
	out.ToolChoice = toolChoice
	// anthropic 把「禁止并行工具调用」嵌在 tool_choice 里（disable_parallel_tool_use），
	// 与 OpenAI 两系顶层的 parallel_tool_calls 是同一维度、反相极性。归一进 IR 的
	// ParallelToolCalls：同族原样回写，跨族经既有机制与 parallel_tool_calls 互转。
	// 只认显式 true（禁止）；false 与缺席都是上游默认（允许并行），不替客户端表态。
	if w.ToolChoice != nil && w.ToolChoice.DisableParallelToolUse != nil && *w.ToolChoice.DisableParallelToolUse {
		forbid := false
		out.ParallelToolCalls = &forbid
	}

	if w.Thinking != nil {
		// type 有 enabled / disabled / adaptive 三种取值，都是客户端的明确
		// 表态，所以这里一定给出 true 或 false，绝不留 nil——nil 是「没提」
		// 那一档。adaptive 是官方推荐的现代形态（enabled 已标废弃）：模型
		// 自主决定思考量，不带预算。
		//
		// 三种之外的取值（大小写写错、上游新增档、畸形）一律 400，不能默认
		// 落进 disabled：那会把「客户端要求思考」静默改写成「明令模型别思考」，
		// 出站编码器还会忠实地把 disabled 写回去。未知枚举拒收与本文件
		// decodeToolChoice、以及 response_format/text.format 的处置一致。
		switch w.Thinking.Type {
		case "enabled", "disabled", "adaptive":
		default:
			return nil, wrapField("thinking.type",
				fmt.Errorf("unknown thinking type %q, want one of enabled/disabled/adaptive", w.Thinking.Type))
		}
		enabled := w.Thinking.Type == "enabled" || w.Thinking.Type == "adaptive"
		out.Thinking = &ir.ThinkingConfig{
			Enabled:      &enabled,
			Adaptive:     w.Thinking.Type == "adaptive",
			Display:      w.Thinking.Display,
			BudgetTokens: w.Thinking.BudgetTokens,
		}
	}
	if w.Metadata != nil && w.Metadata.UserID != "" {
		out.Metadata = map[string]string{"user_id": w.Metadata.UserID}
	}
	// output_config.format 只有 json_schema 一种 type，且恒为严格语义
	//（没有 strict 开关也没有名称位，与 gemini 的 responseSchema 同款）。
	// 非 json_schema 的 type 与空 schema 都按没给处理：空约束写出来上游也是
	// 自由文本，不能凭空发明一个不存在的诉求进 IR。
	if f := w.OutputConfig; f != nil && f.Format != nil &&
		f.Format.Type == "json_schema" && len(f.Format.Schema) > 0 &&
		string(f.Format.Schema) != "null" {
		out.ResponseFormat = &ir.ResponseFormat{
			Kind:   ir.ResponseFormatSchema,
			Schema: string(f.Format.Schema),
		}
		strict := true
		out.ResponseFormat.Strict = &strict
	}
	// output_format 是同一诉求的 beta 旧槽位（官方已废弃，老客户端还在发）：
	// 同形同判据。两槽同给时 output_config.format 已先落 IR，新槽胜出；
	// 只有新槽缺席才回落旧槽。编码恒写新槽，不产出旧键。
	if out.ResponseFormat == nil {
		if f := w.OutputFormat; f != nil &&
			f.Type == "json_schema" && len(f.Schema) > 0 &&
			string(f.Schema) != "null" {
			out.ResponseFormat = &ir.ResponseFormat{
				Kind:   ir.ResponseFormatSchema,
				Schema: string(f.Schema),
			}
			strict := true
			out.ResponseFormat.Strict = &strict
		}
	}
	// output_config.effort 原值进 IR Thinking.Effort（值集是 OpenAI 的子集，
	// 无需翻译）。effort 独立出现（没带 thinking 块）也算开了思考。
	if f := w.OutputConfig; f != nil && f.Effort != "" {
		if out.Thinking == nil {
			out.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOn()}
		}
		out.Thinking.Effort = f.Effort
	}
	// output_config.task_budget（beta）：跨上下文会话级 token 预算，anthropic 专属、
	// 无跨族等价物，不解析、原文透传（同 mcp_servers/diagnostics 纪律）。显式 null
	// 与空壳 {} 归一为没给：total/type 是官方必填键，空壳不承载任何预算声明，原样
	// 回写反而向上游凭空造出一个非法 task_budget 壳（同 container 空壳归一纪律）。
	if f := w.OutputConfig; f != nil && len(f.TaskBudget) > 0 && string(f.TaskBudget) != "null" {
		var shell map[string]json.RawMessage
		if err := json.Unmarshal(f.TaskBudget, &shell); err != nil || len(shell) > 0 {
			out.OutputTaskBudget = f.TaskBudget
		}
	}
	// 顶层缓存便捷糖与推理地理偏好原值进 IR；不展开、不映射。
	if w.CacheControl != nil {
		out.TopCacheCtl = w.CacheControl.Type
		out.TopCacheTTL = w.CacheControl.TTL
	}
	out.InferenceGeo = w.InferenceGeo
	// container 两形态（string 简写 / {id,skills} 对象）统一进 IR。
	ct, err := decodeContainerParam(w.Container)
	if err != nil {
		return nil, wrapField("container", err)
	}
	out.Container = ct
	// 原值进 IR，跨族映射是出站编码的事（codec.MapServiceTier）。
	out.ServiceTier = w.ServiceTier
	out.Speed = w.Speed
	// mcp_servers / context_management 原文透传（不解析）：同族出站原样回写，
	// 跨族无等价槽位、整块丢弃由 DescribeLossy 报出。显式 null 归一为没给，
	// 否则这个 4 字节字面量会被当成客户端给过的配置写回线上。
	if len(w.McpServers) > 0 && string(w.McpServers) != "null" {
		out.McpServers = w.McpServers
	}
	if len(w.ContextManagement) > 0 && string(w.ContextManagement) != "null" {
		out.ContextManagement = w.ContextManagement
	}
	// diagnostics（请求级诊断，{previous_message_id}）同款原文透传 + 显式 null 归一。
	if len(w.Diagnostics) > 0 && string(w.Diagnostics) != "null" {
		out.Diagnostics = w.Diagnostics
	}
	// server_timeout_minutes（anthropic 2.25.0 服务端工作时长上界）：IR 无槽位，按位取原文
	// 探测真实载荷报出（与 noteToolResultStatus 同款纪律）。
	noteServerTimeout(body, out)
	// fallback_credit_token（anthropic 2.25.0 beta 回退信用令牌）：IR 无槽位，按位取原文
	// 探测真实载荷报出（与 noteServerTimeout 同款纪律）。
	noteFallbackCreditToken(body, out)
	// tool_result.status（anthropic 2.25.0 新增生命周期态）：IR 无槽位，按位取原文
	// 计数报出（与 rawTools 再扫同款「主结构已校验、按位取原文」纪律）。
	noteToolResultStatus(body, out)
	// billing_policy（anthropic 2.25.0 beta 计费策略，bill_to=user_profile 真实载荷）：
	// IR 无槽位，按位取原文探测真实载荷报出（与 noteToolResultStatus 同款纪律）。
	noteBillingPolicy(body, out)
	// fallbacks（anthropic 2.25.0 beta 服务端拒答回退链）：IR 无槽位，按位取原文
	// 探测真实载荷报出（与 noteToolResultStatus 同款纪律）。
	noteFallbacks(body, out)
	// thinking.block_binding（anthropic 2.25.0 beta thinking 块绑定控制）：IR 无槽位，
	// 按位取原文探测真实载荷报出（与 noteFallbacks 同款纪律；不触 thinking 本体建模）。
	noteThinkingBlockBinding(body, out)
	// resumption（anthropic 2.25.0 beta 回合续传配置）：IR 无槽位，按位取原文
	// 探测真实载荷报出（与 noteToolResultStatus 同款纪律）。
	noteResumption(body, out)
	// compaction（anthropic 2.25.0 beta 压缩配置，区别 compaction 块）：IR 无槽位，按位取原文
	// 探测真实载荷报出（与 noteResumption 同款纪律）。
	noteCompactionConfig(body, out)
	// thread（anthropic 2.25.0 beta 服务端会话线程 create/continue）：IR 无槽位，按位取原文
	// 探测真实载荷报出（与 noteCompactionConfig 同款纪律）。
	noteThread(body, out)
	return out, nil
}

// noteThread 探测请求体顶层 beta 服务端会话线程配置 thread（官方 anthropic 2.25.0
// beta message_create_params.thread，BetaMessageThreadParam）。ir.Request 无 thread
// 槽位，解码即丢（连同族往返）：这里按位取原文，真实载荷（type==create 或
// type==continue 携非空 previous_message_id）发一条注记。空壳/缺席/null/非对象/
// 未知 type/continue 空 id 静默（规则 a，不新增拒绝路径）。主结构已由 wireRequest
// 校验，这一遍只按位取原文，解析失败保持沉默即可。
func noteThread(body []byte, out *ir.Request) {
	var raw struct {
		Thread json.RawMessage `json:"thread"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return
	}
	if threadPayload(raw.Thread) {
		out.DecodeNotes = append(out.DecodeNotes, codec.ThreadDropNote())
	}
}

// threadPayload 判定 thread 是否真实载荷：type==create（请求服务端持有会话状态）
// 计数；type==continue 仅当携带非空 previous_message_id 才计数（官方该键必填，
// 空串/缺席不指向任何上一响应，属空壳、不承载续话声明）。空/null/缺席/非对象/
// 空壳/未知 type 同样不算载荷（规则 a）。不新增拒绝路径：畸形值只是不计入，
// 请求照常解码。
func threadPayload(raw json.RawMessage) bool {
	if len(raw) == 0 || string(raw) == "null" {
		return false
	}
	var obj struct {
		Type              string `json:"type"`
		PreviousMessageID string `json:"previous_message_id"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return false
	}
	switch obj.Type {
	case "create":
		return true
	case "continue":
		return obj.PreviousMessageID != ""
	}
	return false
}

// noteToolResultStatus 扫描请求体里 tool_result 块上新增的生命周期态 status
// （官方 anthropic 2.25.0 tool_result_block_param.status，枚举 running|completed|failed）。
// ir.ToolResult 无 status 槽位，解码即丢（连同族往返）：这里按位取原文计数，
// 真实载荷（running/failed）计一次，聚合发一条注记。completed 与缺省语义等价、
// 空壳/缺席/非字符串不计（规则 a，不新增拒绝路径）。主结构已由 wireRequest 校验，
// 这一遍只按位取原文，解析失败保持沉默即可。
func noteToolResultStatus(body []byte, out *ir.Request) {
	var raw struct {
		Messages []struct {
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return
	}
	n := 0
	for _, m := range raw.Messages {
		var blocks []json.RawMessage
		if err := json.Unmarshal(m.Content, &blocks); err != nil {
			continue // 字符串 content 或畸形：无 tool_result 块
		}
		for _, b := range blocks {
			var blk struct {
				Type   string          `json:"type"`
				Status json.RawMessage `json:"status"`
			}
			if err := json.Unmarshal(b, &blk); err != nil || blk.Type != "tool_result" {
				continue
			}
			if toolResultStatusPayload(blk.Status) {
				n++
			}
		}
	}
	if n > 0 {
		out.DecodeNotes = append(out.DecodeNotes, codec.ToolResultStatusDropNote(n))
	}
}

// toolResultStatusPayload 判定 status 是否真实载荷：仅 running/failed 计数。
// completed 与「缺省 status 且 is_error=false」语义等价（官方「Without status, the
// call ends ... as completed otherwise」），不承载额外信息；空/null/缺席/非字符串
// 同样不算载荷（规则 a）。不新增拒绝路径：畸形值只是不计入，请求照常解码。
func toolResultStatusPayload(raw json.RawMessage) bool {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return false
	}
	return s == "running" || s == "failed"
}

// noteFallbackCreditToken 探测请求体顶层 beta 回退信用令牌 fallback_credit_token（官方
// anthropic 2.25.0 beta message_create_params.fallback_credit_token，FallbackCreditToken）。
// ir.Request 无 fallback_credit_token 槽位，解码即丢（连同族往返）：这里按位取原文，
// 真实载荷（非空 token，裸字符串或对象形）发一条注记。空串/空壳/缺席/null/非字符串
// 非对象静默（规则 a，不新增拒绝路径）。主结构已由 wireRequest 校验，这一遍只按位取
// 原文，解析失败保持沉默即可。
func noteFallbackCreditToken(body []byte, out *ir.Request) {
	var raw struct {
		FallbackCreditToken json.RawMessage `json:"fallback_credit_token"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return
	}
	if fallbackCreditTokenPayload(raw.FallbackCreditToken) {
		out.DecodeNotes = append(out.DecodeNotes, codec.FallbackCreditTokenDropNote())
	}
}

// fallbackCreditTokenPayload 判定 fallback_credit_token 是否真实载荷：裸字符串仅非空
// 计数；对象形仅当 token 非空计数（官方 token 必填，mode 只改兑付失败行为——strict
// 默认与裸字符串等价、best_effort 放宽——不改变「携带令牌兑付信用」这一真实表态，
// 空壳对象 {} 不承载任何令牌）。空串/null/缺席/畸形同样不算载荷（规则 a）。
// 不新增拒绝路径：畸形值只是不计入，请求照常解码。
func fallbackCreditTokenPayload(raw json.RawMessage) bool {
	if len(raw) == 0 || string(raw) == "null" {
		return false
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s != ""
	}
	var obj struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return false
	}
	return obj.Token != ""
}

// noteFallbacks 探测请求体顶层 beta 服务端拒答回退配置 fallbacks（官方 anthropic 2.25.0
// beta message_create_params.fallbacks）。ir.Request 无 fallbacks 槽位，解码即丢（连同族
// 往返）：这里按位取原文，真实载荷（非空候选模型链或 "default"）发一条注记。
// 空数组/空壳条目/缺席/null/非数组非字符串静默（规则 a，不新增拒绝路径）。主结构已由
// wireRequest 校验，这一遍只按位取原文，解析失败保持沉默即可。
func noteFallbacks(body []byte, out *ir.Request) {
	var raw struct {
		Fallbacks json.RawMessage `json:"fallbacks"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return
	}
	if fallbacksPayload(raw.Fallbacks) {
		out.DecodeNotes = append(out.DecodeNotes, codec.FallbacksDropNote())
	}
}

// fallbacksPayload 判定 fallbacks 是否真实载荷：字符串 "default"（请求服务端定义的默认
// 回退链，显式 opt-in）计数；数组仅当至少一个条目携带非空 model 才计数（官方
// BetaFallbackParam model 必填，空壳条目 {} 不承载任何替代模型声明）。空数组与缺席语义
// 等价（无回退），空/null/缺席/其他字符串/畸形同样不算载荷（规则 a）。不新增拒绝路径：
// 畸形值只是不计入，请求照常解码。
func fallbacksPayload(raw json.RawMessage) bool {
	if len(raw) == 0 || string(raw) == "null" {
		return false
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s == "default"
	}
	var entries []struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(raw, &entries); err != nil {
		return false
	}
	for _, e := range entries {
		if e.Model != "" {
			return true
		}
	}
	return false
}

// noteBillingPolicy 探测请求体顶层 beta 计费策略 billing_policy（官方 anthropic 2.25.0
// beta message_create_params.billing_policy，BetaBillingPolicyParam）。ir.Request 无
// billing_policy 槽位，解码即丢（连同族往返）：这里按位取原文，真实载荷
// （type==billing_policy 且 bill_to==user_profile）发一条注记。bill_to=self 是显式
// 默认与缺席语义等价，空壳/缺席/null/非对象/未知 type 静默（规则 a，不新增拒绝路径）。
// 主结构已由 wireRequest 校验，这一遍只按位取原文，解析失败保持沉默即可。
func noteBillingPolicy(body []byte, out *ir.Request) {
	var raw struct {
		BillingPolicy json.RawMessage `json:"billing_policy"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return
	}
	if billingPolicyPayload(raw.BillingPolicy) {
		out.DecodeNotes = append(out.DecodeNotes, codec.BillingPolicyDropNote())
	}
}

// billingPolicyPayload 判定 billing_policy 是否真实载荷：仅 type==billing_policy 且
// bill_to==user_profile 计数（把请求计费到用户画像背后的客户组织，是客户端的非默认
// 真实表态）。bill_to=self 与缺席语义等价（显式默认、计费到调用方），bill_to 缺席
// 同样落默认；空/null/缺席/非对象/空壳/未知 type 同样不算载荷（规则 a）。
// 不新增拒绝路径：畸形值只是不计入，请求照常解码。
func billingPolicyPayload(raw json.RawMessage) bool {
	if len(raw) == 0 || string(raw) == "null" {
		return false
	}
	var obj struct {
		Type   string `json:"type"`
		BillTo string `json:"bill_to"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return false
	}
	return obj.Type == "billing_policy" && obj.BillTo == "user_profile"
}

// noteResumption 探测请求体顶层 beta 回合续传配置 resumption（官方 anthropic 2.25.0
// beta message_create_params.resumption）。ir.Request 无 resumption 槽位，解码即丢
// （连同族往返）：这里按位取原文，真实载荷（type==enabled，含/不含续传 token）发一条
// 注记。disabled 与缺省语义等价、空壳/缺席/null/非对象不计（规则 a，不新增拒绝路径）。
// 主结构已由 wireRequest 校验，这一遍只按位取原文，解析失败保持沉默即可。
func noteResumption(body []byte, out *ir.Request) {
	var raw struct {
		Resumption json.RawMessage `json:"resumption"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return
	}
	if resumptionPayload(raw.Resumption) {
		out.DecodeNotes = append(out.DecodeNotes, codec.ResumptionDropNote())
	}
}

// resumptionPayload 判定 resumption 是否真实载荷：仅 type==enabled 计数（开启续传，
// 无论是否携带续传 token）。disabled 是显式默认、与缺省语义等价（官方「{"type":
// "disabled"}, the default, returns no token」），不承载额外信息；空/null/缺席/
// 非对象/空壳同样不算载荷（规则 a）。不新增拒绝路径：畸形值只是不计入，请求照常解码。
func resumptionPayload(raw json.RawMessage) bool {
	if len(raw) == 0 || string(raw) == "null" {
		return false
	}
	var obj struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return false
	}
	return obj.Type == "enabled"
}

// noteThinkingBlockBinding 探测请求体 thinking 内 beta 块绑定控制 block_binding（官方
// anthropic 2.25.0 beta_thinking_config_enabled_param.block_binding / adaptive 同款，
// BetaThinkingBlockBindingParam）。ir.ThinkingConfig 无 block_binding 槽位，解码即丢
// （连同族往返）：这里按位取原文，真实载荷（prefix_mismatch_behavior==drop_block）发
// 一条注记。error 是显式默认与缺席语义等价、空对象 {} 全默认，缺席/null/非对象/畸形
// 静默（规则 a，不新增拒绝路径）。本函数只读 body.thinking.block_binding 原文，不触
// thinking 本体 IR 建模与出站锁定 shaping（budget 钳制/adaptive 折叠）。主结构已由
// wireRequest 校验，这一遍只按位取原文，解析失败保持沉默即可。
func noteThinkingBlockBinding(body []byte, out *ir.Request) {
	var raw struct {
		Thinking json.RawMessage `json:"thinking"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return
	}
	if thinkingBlockBindingPayload(raw.Thinking) {
		out.DecodeNotes = append(out.DecodeNotes, codec.ThinkingBlockBindingDropNote())
	}
}

// thinkingBlockBindingPayload 判定 thinking.block_binding 是否真实载荷：仅
// prefix_mismatch_behavior==drop_block 计数（容忍陈旧 thinking 块、移除失败块让请求
// 继续，是客户端的非默认真实表态）。error 与缺席语义等价（显式默认、400 拒绝），
// 空对象 {} 官方「every field is optional; an empty object means every default」；
// thinking 缺席/null/非对象、block_binding 缺席/null/非对象/空壳/未知行为值同样
// 不算载荷（规则 a）。不新增拒绝路径：畸形值只是不计入，请求照常解码。
func thinkingBlockBindingPayload(raw json.RawMessage) bool {
	if len(raw) == 0 || string(raw) == "null" {
		return false
	}
	var thinking struct {
		BlockBinding json.RawMessage `json:"block_binding"`
	}
	if err := json.Unmarshal(raw, &thinking); err != nil {
		return false
	}
	binding := thinking.BlockBinding
	if len(binding) == 0 || string(binding) == "null" {
		return false
	}
	var obj struct {
		PrefixMismatchBehavior string `json:"prefix_mismatch_behavior"`
	}
	if err := json.Unmarshal(binding, &obj); err != nil {
		return false
	}
	return obj.PrefixMismatchBehavior == "drop_block"
}

// noteCompactionConfig 探测请求体顶层 beta 压缩配置 compaction（官方 anthropic 2.25.0
// beta message_create_params.compaction，BetaCompactionConfigParam）。ir.Request 无 compaction
// 配置槽位，解码即丢（连同族往返）：这里按位取原文，真实载荷（type==summarize，
// 含/不含 instructions）发一条注记。空壳/缺席/null/非对象/未知 type 静默（规则 a，
// 不新增拒绝路径）。主结构已由 wireRequest 校验，这一遍只按位取原文，解析失败保持沉默即可。
func noteCompactionConfig(body []byte, out *ir.Request) {
	var raw struct {
		Compaction json.RawMessage `json:"compaction"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return
	}
	if compactionConfigPayload(raw.Compaction) {
		out.DecodeNotes = append(out.DecodeNotes, codec.CompactionConfigDropNote())
	}
}

// compactionConfigPayload 判定 compaction 是否真实载荷：仅 type==summarize 计数（官方
// 「There is no trigger and no pause flag: sending the parameter compacts」，发即压缩）。
// instructions 是可选摘要提示替换，空或纯空白官方视为缺席，不改变压缩请求性质；
// 空/null/缺席/非对象/空壳/未知 type 同样不算载荷（规则 a）。不新增拒绝路径：
// 畸形值只是不计入，请求照常解码。
func compactionConfigPayload(raw json.RawMessage) bool {
	if len(raw) == 0 || string(raw) == "null" {
		return false
	}
	var obj struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return false
	}
	return obj.Type == "summarize"
}

// decodeContainerParam 解请求侧 container：string 简写（仅 id）或
// {id, skills} 对象。空/显式 null 都视为没给；无 id 无 skills 的空对象壳
// （{} / {"skills":[]} / {"id":""} 等）与 null/缺席语义等价——没有容器复用
// 标识、没有技能声明，上游行为与完全没给一致——同样归一为 nil，否则跨族
// 误报「dropped container」假阳性、同族往返还回写空串简写 container:""
// （注记当且仅当真实丢弃，误报与漏报同为缺口）。string 简写与带 id/skills
// 的实载荷不受影响。
func decodeContainerParam(raw json.RawMessage) (*ir.Container, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var id string
	if err := json.Unmarshal(raw, &id); err == nil {
		return &ir.Container{ID: id}, nil
	}
	var p containerParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("decode container: %w", err)
	}
	if p.ID == "" && len(p.Skills) == 0 {
		return nil, nil
	}
	ct := &ir.Container{ID: p.ID}
	for _, s := range p.Skills {
		ct.Skills = append(ct.Skills, ir.Skill{SkillID: s.SkillID, Type: s.Type, Version: s.Version})
	}
	return ct, nil
}

// noteServerTimeout 探测请求体顶层服务端工作时长上界 server_timeout_minutes（官方
// anthropic 2.25.0 beta message_create_params.server_timeout_minutes）。ir.Request 无
// server_timeout_minutes 槽位，解码即丢（连同族往返）：这里按位取原文，真实载荷
// （15..59 整数非默认上界）发一条注记。60 是显式默认与缺席语义等价，缺席/null/
// 非整数/越界静默（规则 a，不新增拒绝路径）。主结构已由 wireRequest 校验，这一遍只按位
// 取原文，解析失败保持沉默即可。
func noteServerTimeout(body []byte, out *ir.Request) {
	var raw struct {
		ServerTimeoutMinutes json.RawMessage `json:"server_timeout_minutes"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return
	}
	if serverTimeoutPayload(raw.ServerTimeoutMinutes) {
		out.DecodeNotes = append(out.DecodeNotes, codec.ServerTimeoutDropNote())
	}
}

// serverTimeoutPayload 判定 server_timeout_minutes 是否真实载荷：仅 15..59 整数计数
// （官方「an integer from 15 to 60. The default is 60」，非默认上界才是客户端的真实表态）。
// 60 与缺席语义等价（显式默认），空/null/缺席/非整数（字符串/浮点）/越界同样不算载荷
// （规则 a）。不新增拒绝路径：畸形值只是不计入，请求照常解码。
func serverTimeoutPayload(raw json.RawMessage) bool {
	if len(raw) == 0 || string(raw) == "null" {
		return false
	}
	// 官方形是裸整数：json.Number 连加引号的合法数字字符串（"30"）也收，
	// 先排除字符串字面量，只认数字字面量。
	if raw[0] == '"' {
		return false
	}
	var n json.Number
	if err := json.Unmarshal(raw, &n); err != nil {
		return false
	}
	v, err := n.Int64()
	if err != nil {
		return false
	}
	return v >= 15 && v < 60
}

// decodeContainer 响应侧容器回显进 IR。
func decodeContainer(c *container) *ir.Container {
	if c == nil {
		return nil
	}
	ct := &ir.Container{ID: c.ID, ExpiresAt: c.ExpiresAt}
	for _, s := range c.Skills {
		ct.Skills = append(ct.Skills, ir.Skill{SkillID: s.SkillID, Type: s.Type, Version: s.Version})
	}
	return ct
}

// encodeContainerInfo 响应侧回写：IR -> {id, expires_at, skills}。
func encodeContainerInfo(ct *ir.Container) *container {
	if ct == nil {
		return nil
	}
	out := &container{ID: ct.ID, ExpiresAt: ct.ExpiresAt}
	for _, s := range ct.Skills {
		out.Skills = append(out.Skills, containerSkill{SkillID: s.SkillID, Type: s.Type, Version: s.Version})
	}
	return out
}

// decodeContent 认字符串与块数组两种形态。Anthropic 允许
// content 直接是字符串，等价于单个 text 块。
func decodeContent(raw json.RawMessage) ([]ir.Block, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		if text == "" {
			return nil, nil
		}
		return []ir.Block{{Type: ir.BlockText, Text: text}}, nil
	}
	return decodeBlocks(raw)
}

// decodeBlocks 逐块解析 block 数组。必须逐块而不是一次性 []wireBlock：
// Anthropic 在不同块型上复用同一个键名承载不同形状——source 在 document 块上
// 是对象、在 search_result 块上是字符串。一次性解析时任一块的形状冲突都会让
// 整个 Unmarshal 失败，同消息的其他块（包括用户真正在问的那句话）随之全部蒸发，
// 调用方只拿到一个错误。逐块解析让冲突块降级成不透明块，兄弟块照常解码。
func decodeBlocks(raw json.RawMessage) ([]ir.Block, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var raws []json.RawMessage
	if err := json.Unmarshal(raw, &raws); err != nil {
		return nil, fmt.Errorf("must be a string or a block array: %w", err)
	}
	out := make([]ir.Block, 0, len(raws))
	for _, r := range raws {
		block, ok, err := decodeRawBlock(r)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, block)
		}
	}
	return out, nil
}

// decodeRawBlock 解析单个块的原文。块内字段形状冲突（如 source 在该块型上是
// 字符串而非对象）时整块留成不透明块供同族回吐——丢弃它会破坏 assistant 历史里
// server_tool_use 与结果块的配平，上游按配平校验拒整轮。连判别值都读不出来才算
// 真畸形，报错（与本仓「输入未知即拒」一致）。
func decodeRawBlock(raw json.RawMessage) (ir.Block, bool, error) {
	var b wireBlock
	if err := json.Unmarshal(raw, &b); err != nil {
		if wt := wireTypeOf(raw); wt != "" {
			return ir.Block{Type: ir.BlockOpaque,
				Opaque: &ir.Opaque{WireType: wt, Body: raw, From: Name}}, true, nil
		}
		return ir.Block{}, false, fmt.Errorf("content element is not a valid block: %w", err)
	}
	return decodeBlock(b, raw)
}

// wireTypeOf 只从块原文里抠出判别值 type，供形状冲突时给不透明块定型。
func wireTypeOf(raw json.RawMessage) string {
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return ""
	}
	return head.Type
}

// decodeBlock 已知块型的解码。raw 是块的原始 JSON，供 default 分支把未知块
// 整块留成不透明块——未知块型的载荷形状由上游定义，逐字段猜必丢内容。
// 返回 ok=false 表示该块要丢弃（当前仅伴随 error 出现）。
func decodeBlock(b wireBlock, raw json.RawMessage) (ir.Block, bool, error) {
	out := ir.Block{}
	if b.CacheControl != nil {
		out.CacheCtl = b.CacheControl.Type
		out.CacheTTL = b.CacheControl.TTL
	}

	switch b.Type {
	case blockText:
		out.Type = ir.BlockText
		out.Text = b.Text
		out.Citations = decodeCitations(b.Citations)
	case blockImage, blockDocument:
		if b.Source == nil {
			return out, false, fmt.Errorf("%s block needs a source", b.Type)
		}
		// document 的 source.type=content（官方 union 第四种形态，正文是字符串或
		// text/image 块数组）归不透明块，不投进 Media：Media 只有 base64 / URL
		// 两种载体，装不下块数组。此前它落进下面被当 base64 处理——Data 取空、
		// MIME 兜底成 application/pdf，重新编码后写出一个连 data 键都没有的
		// base64 PDF source（官方 Base64PDFSourceParam.data 是 Required），正文
		// 全丢、形状还非法，上游直接 400。归不透明块后同族原样带回无损，跨族由
		// 编码器报错（见 encodeBlock 的 BlockOpaque），两者都比伪造诚实。
		if b.Type == blockDocument && b.Source.Type == "content" {
			out.Type = ir.BlockOpaque
			out.Opaque = &ir.Opaque{WireType: b.Type, Body: raw, From: Name}
			return out, true, nil
		}
		media := &ir.Media{
			MediaType: b.Source.MediaType,
			Data:      b.Source.Data,
			URL:       b.Source.URL,
			// type=file 源只带 file_id（非官方标准源，部分代理上游会发；官方
			// anthropic 0.105.2 的 image/document source union 不含 file）。
			// 仍读进 Media.FileID：跨族投给原生收 file_id 的目标（responses）可用，
			// 投给 anthropic 自身则由出站跳过并报损，绝不伪造 source.type=file。
			FileID: b.Source.FileID,
		}
		if b.Source.Type != "text" { // text 源是原始 UTF-8，交给下方 R127 分支处理
			if b.Source.Type == "url" && media.URL != "" {
				// 客户端把内联 data URI 放进了 url 源：拆回 base64 Data 槽，清空伪 URL。
				if mt, payload, ok := splitAnthropicDataURI(media.URL); ok {
					if media.MediaType == "" {
						media.MediaType = mt
					}
					media.Data = normalizeAnthropicBase64(payload)
					media.URL = ""
				}
			} else if media.Data != "" {
				// base64 源 data 槽若被误塞了完整 data URI 头或折行，统一归一为纯标准 base64。
				media.Data = normalizeAnthropicBase64(media.Data)
			}
		}
		// transformations.oversized_image 是图片块专属的渲染指令（官方只在
		// image_block_param 上有此键），故仅图片块读入：同族逐字往返，跨族由有损
		// 诊断报出。此前 wireBlock 未建模该键，逐字段重建的 image 块把它静默丢掉。
		if b.Type == blockImage && b.Transformations != nil {
			media.OversizedImage = b.Transformations.OversizedImage
		}
		if b.Type == blockDocument && b.Source.Type == "text" {
			// PlainTextSourceParam.data 是原始 UTF-8 纯文本，不是 base64；IR Media.Data
			// 约定一律存 base64。先转码再入槽，否则 Chat/Responses 编码器会把它原样
			// 拼进 data:<mime>;base64,<...>，产出解不开的非 base64 字符串。
			media.Data = base64.StdEncoding.EncodeToString([]byte(b.Source.Data))
			if media.MediaType == "" {
				media.MediaType = "text/plain"
			}
		}
		if b.Type == blockDocument {
			// document 块的两项配置（用途旁注 context 与引用开关 citations.enabled）
			// 落进 Media：同族逐字往返，跨族由有损诊断报出（见 DocumentConfigDropNote）。
			// citations 键在 document 块上承载 {"enabled":bool} 配置对象而非引用数组，
			// 故走 decodeCitationsConfig 而非 decodeCitations。
			media.Context = b.Context
			media.CitationsEnabled = decodeCitationsConfig(b.Citations)
			// 官方 document.title 是本协议唯一能承载附件文件名的槽位，落进 Media.Name：
			// 同族往返逐字带回，跨族由各自编码器保全（chat/responses 的 Filename、
			// gemini 的 displayName）或在装不下时报出。
			media.Name = b.Title
		}
		// 两个容器同形，块类型按 media type 判定而非容器名：
		// document 容器里也可能装别的类型。
		out.Type = codec.MediaKindFor(codec.SniffMediaType(media))
		// type=file 源没有内联字节可嗅（media_type 恒空），SniffMediaType 给不出
		// 类型 → MediaKindFor 一律落 BlockFile，会丢掉「这是图片还是文档」。容器名
		// 此刻是唯一信号，按 wire 块型还原，保证同族往返图片仍是图片、文档仍是文档
		//（跨族投递与有损诊断仍区分图片与通用文档）。
		// type=url 源同理：官方 URLImageSourceParam / URLPDFSourceParam 只有 type 与 url、
		// 本就不带 media_type；CDN 签名链接等无扩展名 URL 嗅不出后缀时，也应按容器名
		// 还原块型，而不是把图片/PDF 误判成 BlockFile 再降级成文本。若 URL 后缀已明确
		// 嗅出类型（如 .png/.mp3），SniffMediaType 非空，仍优先按 media type 判定。
		if b.Source.Type == "file" || (b.Source.Type == "url" && codec.SniffMediaType(media) == "") {
			if b.Type == blockImage {
				out.Type = ir.BlockImage
			} else {
				out.Type = ir.BlockDocument
			}
		}
		out.Media = media
	case blockToolUse:
		out.Type = ir.BlockToolUse
		out.ToolUse = &ir.ToolUse{ID: b.ID, Name: b.Name, Input: string(b.Input),
			Caller: b.Caller, ToolsetName: b.ToolsetName}
	case blockToolResult:
		content, err := decodeContent(b.Content)
		if err != nil {
			return out, false, fmt.Errorf("tool_result content: %w", err)
		}
		out.Type = ir.BlockToolResult
		out.ToolResult = &ir.ToolResult{
			ToolUseID: b.ToolUseID,
			Content:   content,
			IsError:   b.IsError,
			// toolset_name 同族逐字往返：与 tool_use 的 caller/toolset_name 同规矩
			//（见上方 blockToolUse 分支），纯 provenance，本网关不据其分支，但同族
			// 往返必须原样带回。此前 wireBlock 已建模该键、解码却不读，被
			// json.Unmarshal 静默吞掉——与 tool_use 侧（轮次28）不对称。
			ToolsetName: b.ToolsetName,
		}
	case blockThinking:
		out.Type = ir.BlockThinking
		sig := ""
		if b.Signature != nil {
			sig = *b.Signature
		}
		thText := ""
		if b.Thinking != nil {
			thText = *b.Thinking
		}
		out.Thinking = &ir.Thinking{
			Text:          thText,
			Signature:     sig,
			SignatureFrom: Name,
		}
	case blockRedactedThinking:
		// 载荷是加密的，本服务无法解读，但同族往返必须逐字保留：Anthropic 的
		// 续话校验要求上一轮的涂抹块原样带回，丢掉它多轮对话会断链。带密文进 IR，
		// 出站时同族（anthropic）逐字回吐，跨族丢弃并报有损。
		out.Type = ir.BlockThinking
		out.Thinking = &ir.Thinking{Redacted: true, RedactedData: b.Data, SignatureFrom: Name}
	case blockServerToolUse:
		// 托管工具调用：放行而不是报 unknown——多轮历史里带 web_search
		// 痕迹的同族往返是合法输入，拒收会让客户端整轮 400。
		out.Type = ir.BlockServerToolUse
		out.ServerToolUse = &ir.ServerToolUse{ID: b.ID, Name: b.Name, Input: string(b.Input),
			Caller: b.Caller}
	case blockWebSearchToolResult:
		out.Type = ir.BlockWebSearchToolResult
		wsr := decodeWebSearchToolResult(b.ToolUseID, b.Content)
		// caller 是响应侧必填、请求侧可选的发起方标记，与 tool_use /
		// server_tool_use 同口径逐字回吐，同族往返才无损。decodeWebSearchToolResult
		// 恒返回非 nil，直接在其上补 caller。
		wsr.Caller = b.Caller
		out.WebSearchToolResult = wsr
	case blockContainerUpload:
		// 容器文件引用：放行而不是报 unknown——多轮历史里带模型产出文件引用的
		// 同族往返是合法输入，拒收会让客户端整轮 400。只有 file_id 一个载荷。
		out.Type = ir.BlockContainerUpload
		out.ContainerUpload = &ir.ContainerUploadRef{FileID: b.FileID}
	default:
		// 未知块型原样留成不透明块，不降级成文本也不报错：Anthropic 的服务端
		// 工具结果块（web_fetch / code_execution / bash_code_execution /
		// text_editor_code_execution / tool_search 等）根本没有 text 字段，降级
		// 等于把抓取的网页正文、stdout、文件内容换成一个空文本块，而兄弟
		// server_tool_use 块还留在原地——发给上游的 tool_use/tool_result 配平当场
		// 断裂。同族逐字回吐无损，跨族由编码器报错（见 encodeBlock 的 BlockOpaque）。
		if b.Type == "" {
			return out, false, fmt.Errorf("block missing type")
		}
		out.Type = ir.BlockOpaque
		out.Opaque = &ir.Opaque{WireType: b.Type, Body: raw, From: Name}
	}
	return out, true, nil
}

// decodeWebSearchToolResult web_search_tool_result.content -> IR 结果。
// content 是 union：错误形态是单个对象（web_search_tool_result_error），
// 结果形态是子块数组。只按数组解会把错误对象解出零条结果——「搜索失败」
// 被伪造成「搜索成功但没找到东西」，两种语义对客户端完全不同。
func decodeWebSearchToolResult(toolUseID string, raw json.RawMessage) *ir.WebSearchToolResult {
	out := &ir.WebSearchToolResult{ToolUseID: toolUseID}
	if len(raw) == 0 {
		return out
	}
	var eb webSearchToolErrorBlock
	if json.Unmarshal(raw, &eb) == nil && eb.ErrorCode != "" {
		out.ErrorCode = eb.ErrorCode
		return out
	}
	var rs []webSearchResultBlock
	if err := json.Unmarshal(raw, &rs); err != nil {
		return out
	}
	for _, r := range rs {
		out.Results = append(out.Results, ir.WebSearchResult{
			Title: r.Title, URL: r.URL, Snippet: r.EncryptedContent, PageAge: r.PageAge,
		})
	}
	return out
}

func decodeToolChoice(tc *wireToolChoice) (*ir.ToolChoice, error) {
	if tc == nil {
		return nil, nil
	}
	switch tc.Type {
	case "auto":
		return &ir.ToolChoice{Mode: ir.ToolChoiceAuto}, nil
	case "any":
		return &ir.ToolChoice{Mode: ir.ToolChoiceAny}, nil
	case "none":
		return &ir.ToolChoice{Mode: ir.ToolChoiceNone}, nil
	case "tool":
		// R6-R8：官方 ToolChoiceToolParam 的 name 是 Required[str]，
		// 空 name 进 IR 后跨族具名编码可能产出 function.name="" 触发上游 400。
		if tc.Name == "" {
			return nil, fmt.Errorf("name is required for tool_choice type tool")
		}
		return &ir.ToolChoice{Mode: ir.ToolChoiceTool, Name: tc.Name}, nil
	default:
		// 未知模式必须报错而非静默回落 nil：nil 是「客户端没提工具选择」那一档，
		// 会把「强制某个工具」悄悄降级成 auto，客户端以为钉死了工具实则没有。
		// 与 chat_completions / responses 两族对未知 mode 一律 400 同口径。
		return nil, fmt.Errorf("unknown tool_choice type %q", tc.Type)
	}
}

// serverParamsOf 把服务端工具的声明参数收进 IR；一个都没给时保持 nil，
// 同族回写一个键也不造（缺省保持缺省）。search_context_size 是 responses
// 原生维度，本协议线体上没有，不进这里。
func serverParamsOf(t wireTool) *ir.ServerParams {
	if t.MaxUses == 0 && len(t.AllowedDomains) == 0 && len(t.BlockedDomains) == 0 && len(t.UserLocation) == 0 {
		return nil
	}
	return &ir.ServerParams{
		MaxUses:        t.MaxUses,
		AllowedDomains: t.AllowedDomains,
		BlockedDomains: t.BlockedDomains,
		UserLocation:   t.UserLocation,
	}
}

func wrapField(field string, err error) error {
	return ir.NewError(ir.ErrInvalidRequest, 400, "invalid_request_error",
		fmt.Sprintf("%s: %v", field, err))
}

func splitAnthropicDataURI(s string) (mime, payload string, ok bool) {
	rest, found := strings.CutPrefix(s, "data:")
	if !found {
		return "", "", false
	}
	head, payload, found := strings.Cut(rest, ",")
	if !found {
		return "", "", false
	}
	i := strings.LastIndex(head, ";")
	if i < 0 || !strings.EqualFold(head[i+1:], "base64") {
		return "", "", false // data:text/plain,hello 等非 base64 data URI 不拆
	}
	mt := head
	if j := strings.Index(head, ";"); j >= 0 {
		mt = head[:j]
	}
	return mt, payload, true
}

func normalizeAnthropicBase64(s string) string {
	orig := s
	if _, d, ok := splitAnthropicDataURI(s); ok {
		s = d
	}
	compact := strings.Map(func(r rune) rune {
		if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			return -1
		}
		return r
	}, s)
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if raw, err := enc.DecodeString(compact); err == nil {
			return base64.StdEncoding.EncodeToString(raw)
		}
	}
	return orig
}
