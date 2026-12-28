package codec

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/codec/schemadialect"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// emptyObjectSchema 是工具 schema 的兜底形态。
//
// 补齐而非省略：anthropic 的 input_schema 必填，gemini 又要求 type 存在，
// 省略字段会拿到不可重试的 400。而「无参数可调用的工具」至少还能被调用。
const emptyObjectSchema = `{"type":"object","properties":{}}`

// ShapeRequest 按目标协议的结构约束调整请求，返回有损说明。
//
// 本函数原地改写 req，调用方须传入自己拥有的副本。
//
// 四个阶段的顺序不可交换：tool_choice 的校验依赖 shapeTools 定下的最终
// 工具集合（被丢弃的工具不能再被指向），采样参数的取舍依赖 thinking
// 是否已被关闭，断点预算依赖 system 折叠后的最终块布局。
//
// 不返回 error：每个分支都有确定的降级路径。返回 error 会逼调用方在
// 「整轮失败」与「忽略错误」之间二选一，而两者都比降级差。
func ShapeRequest(req *ir.Request, name string, caps Capabilities) []string {
	if req == nil {
		return nil
	}
	c := &noteCollector{name: name, model: req.Model}
	ensureNonEmptyMessages(req, c)
	moveToolResultMedia(req, caps, c)
	foldToolResultThinking(req, caps, c)
	shapeTools(req, caps, c)
	shapeResponseFormatObjectSchema(req, caps, c)
	if name == ProtocolAnthropic {
		shapeAnthropicStrictSchemas(req, c)
		shapeAnthropicThinkingModelCaps(req, caps, c)
		shapeAnthropicThinkingFirst(req)
		shapeAnthropicThinkingReplay(req, c)
		shapeAnthropicAdaptiveSampling(req, c)
		shapeUnsupportedForcedToolChoice(req, c)
		shapeAnthropicToolResultCache(req, c)
		shapeAnthropicUserID(req, c)
		shapeAnthropicUserThinkingGuard(req, c)
		shapeAnthropicMessageTextGuard(req, c)
		shapeAnthropicTrailingThinking(req)
		shapeAnthropicPrefillGate(req, c)
		shapeAnthropicToollessHistory(req, c)
	}
	if name == ProtocolChatCompletions || name == ProtocolResponses {
		shapeOpenAINonReasoningOffGate(req, c)
		shapeOpenAIJSONSchemaModelGate(req, c)
		shapeOpenAIJSONSchemaName(req, c)
		shapeOpenAIResponseSchema(req, c)
		shapeOpenAIReasoningSampling(req, name, c)
		shapeOpenAIEffortLadder(req, c)
		shapeUnsupportedForcedToolChoice(req, c)
	}
	if name == ProtocolChatCompletions {
		shapeChatMaxCompletionKey(req, c)
		shapeOpenAIUserFieldBound(req, c)
		shapeOpenAIMetadataBound(req, c)
	}
	if name == ProtocolGemini {
		shapeGeminiAssistantPrefillGate(req, c)
		shapeGeminiThinkingOffModelGate(req, c)
		shapeGeminiThinkingLevelLadder(req, c)
		shapeGeminiThinkingBudgetGate(req, c)
		shapeGemini25ThinkingBudgetClamp(req, c)
		shapeGeminiLogProbs(req, c)
		shapeGeminiSeedRange(req, c)
		shapeGeminiPenaltyParamGate(req, c)
		shapeGeminiSamplingParamGate(req, c)
		shapeGeminiIgnoredSamplingGate(req, c)
	}
	if name == ProtocolResponses {
		shapeOpenAIReasoningContext(req, c)
		shapeOpenAIReasoningSummary(req, c)
		shapeOpenAIUserFieldBound(req, c)
		shapeOpenAIMetadataBound(req, c)
	}
	// 空白停止序列必须先于 shapeParams 的数量上限剔除：否则一条无意义的空白项会
	// 挤占配额，把客户端真正关心的有效序列静默截掉。对所有目标生效——chat/gemini
	// 有条数上限（空白挤配额），anthropic 无上限但同样拒收空白项。
	shapeBlankStopSequences(req, c)
	shapeParams(req, caps, c)
	shapeSystem(req, caps, c)
	if name == ProtocolChatCompletions {
		shapeChatSystemBlockBoundary(req, c)
	}
	budgetCache(req, caps, c)
	// 排在最后：shapeTools 会改工具名、也会丢掉整个工具声明，
	// 而改名会同步改历史里的调用。放在它之前就是对着一批即将变形或
	// 消失的调用算 id 长度。
	shapeToolIDs(req, caps, c)
	if name == ProtocolResponses {
		shapeResponsesItemIDs(req, c)
	}
	return c.notes()
}

// ConversationPlaceholder 是补入的占位用户消息的正文。
//
// 两个用途共用一处字面量：首条消息不是 user 时的补位（anthropic）、
// 与消息序列被清空后的补位（本文件）。分开写两份会在措辞调整时漂移，
// 而这段文本会进提示词，漂移意味着两条路径打掉不同的 prompt cache 前缀。
const ConversationPlaceholder = "(continuing the conversation)"

// ensureNonEmptyMessages 在消息序列为空时补一条最小用户消息。
//
// 四个出站协议都要求非空：anthropic 与 chat_completions 的 messages 字段
// 无 omitempty，空切片序列化成 null；gemini 的 contents 同理；responses
// 的 input 出成 []。四者上游都报字段缺失或类型错的 400。
//
// 补而不是拒：清空是 ir.Sanitize 的修复动作造成的（丢掉无人应答的
// tool_use 后整条消息空了），或者请求本就只有 system。客户端无从预知
// 我们会修到一条不剩，把它变成客户端的错误是错误归因。
func ensureNonEmptyMessages(req *ir.Request, c *noteCollector) {
	if len(req.Messages) > 0 {
		return
	}
	req.Messages = []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{
		{Type: ir.BlockText, Text: ConversationPlaceholder},
	}}}
	c.rewrite("messages", "the message list is empty and this protocol rejects that, "+
		"filled in a minimal user turn")
}

// moveToolResultMedia 把工具结果里的媒体挪到紧随其后的一条用户消息。
//
// 集中在整形阶段而不是各编码器内：三个协议的坏法不同（碾平成文本 / 被上游
// 拒收），但正确的处置只有一个，写三份会漂移。anthropic 不设
// ToolResultTextOnly，这一步对它是空操作，它的 tool_result.content 原生
// 装得下媒体，改动只会把一个正确的形态弄坏。
//
// 同一条消息里多个工具结果的媒体并进同一条用户消息：拆成多条会让模型
// 看到一串没有上下文的图，也会多出几轮空洞的角色交替。
func moveToolResultMedia(req *ir.Request, caps Capabilities, c *noteCollector) {
	if !caps.ToolResultTextOnly {
		return
	}
	out := make([]ir.Message, 0, len(req.Messages))
	moved := false
	// 媒体攒到整段工具结果消息之后再统一落一条用户消息：若在连续两条携带
	// tool_result 的 user 消息之间插入媒体 user 消息，chat 出站会把第二个
	// role:tool 切到 user 之后，违反 OpenAI「role=tool 必须紧跟 assistant
	// tool_calls」的约束（同 Bifrost hoistChatToolResultImages 等整段 tool 结束再冲刷）。
	var pendingMedia []ir.Block
	inToolRun := false
	flushMedia := func() {
		if len(pendingMedia) > 0 {
			out = append(out, ir.Message{Role: ir.RoleUser, Content: pendingMedia})
			pendingMedia = nil
		}
		inToolRun = false
	}
	for _, m := range req.Messages {
		var media []ir.Block
		hasToolResult := false
		for i := range m.Content {
			if m.Content[i].Type != ir.BlockToolResult || m.Content[i].ToolResult == nil {
				continue
			}
			hasToolResult = true
			kept, pulled := SplitToolResultMedia(m.Content[i].ToolResult.Content)
			if len(pulled) == 0 {
				continue
			}
			// 就地改 pointee：本函数的契约是「调用方须传入自己拥有的副本」，
			// 而 ir.Request.Clone 已深拷到 ToolResult.Content。在这一处再复制
			// 一层与本文件其余各步（thinking 预算、嵌套块降级）的做法不一致，
			// 会让读者以为别处漏了防护。
			m.Content[i].ToolResult.Content = kept
			media = append(media, pulled...)
		}
		if m.Role == ir.RoleUser && hasToolResult {
			inToolRun = true
			out = append(out, m)
			if len(media) > 0 {
				moved = true
				pendingMedia = append(pendingMedia, media...)
			}
			continue
		}
		// 工具结果段结束（或本来不在段内）：先把攒下的媒体消息放出再追加本条。
		if inToolRun {
			flushMedia()
		}
		out = append(out, m)
	}
	flushMedia()
	if moved {
		req.Messages = out
		c.put(ToolResultMediaMovedNote(c.name))
	}
}

// noteCollector 按完整注记文本去重（F-05c）：不再按 field 先到先得。
// drop（loss）与 rewrite（info）文本不同，永远不可能互相吞掉；不同工具在
// 同一字段（如 "tool schema"）产生的不同丢失原因也各自保留。完全相同的
// 重复注记仍只报一次，保持输出低噪且确定性排序。
type noteCollector struct {
	name  string
	model string
	seen  map[string]bool
}

func (c *noteCollector) drop(field, why string) {
	c.put(fmt.Sprintf("dropped %s (%s cannot express it: %s)", field, c.name, why))
}

func (c *noteCollector) rewrite(field, why string) {
	c.put(fmt.Sprintf("rewrote %s (%s cannot express it: %s)", field, c.name, why))
}

// replaceLoss 记录「形状被改写但语义有损」的动作：输出 "replaced " 前缀，
// 由 noteVerb 映射为 ActionRewritten + SeverityLoss（F-05b，区别于无损 rewrite）。
func (c *noteCollector) replaceLoss(field, why string) {
	c.put(fmt.Sprintf("replaced %s: %s", field, why))
}

// fill 记录补齐上游必填缺省字段（filled in 前缀由 noteVerb 归为无损 info）。
func (c *noteCollector) fill(field, why string) {
	c.put(fmt.Sprintf("filled in %s (%s requires it: %s)", field, c.name, why))
}

// shapeOpenAIJSONSchemaName 在出站 OpenAI 两系前保证 json_schema.name 满足
// ^[A-Za-z0-9_-]{1,64}$：Anthropic output_config.format 与 Gemini responseSchema
// 入站都没有 schema 名，缺名会被 omitempty 省略触发上游 400。name 只是缓存/标签
// 标识，不参与模型结构约束本身，清洗与补默认均判无损。
func shapeOpenAIJSONSchemaName(req *ir.Request, c *noteCollector) {
	rf := req.ResponseFormat
	if rf == nil || rf.Kind != ir.ResponseFormatSchema || rf.Schema == "" {
		return
	}
	orig := rf.Name
	clean, changed := SanitizeOpenAIJSONSchemaName(orig)
	if !changed {
		return
	}
	rf.Name = clean
	if strings.TrimSpace(orig) == "" {
		c.fill("response_format json_schema name", "defaulted to "+DefaultOpenAIJSONSchemaName)
		return
	}
	c.rewrite("response_format json_schema name", "OpenAI json_schema name must match ^[A-Za-z0-9_-]{1,64}$; sanitized to "+clean)
}

// openAIJSONSchemaUnsupportedModel 只命中官方确认不支持 json_schema 结构化输出的
// 老 OpenAI 快照；新模型与未知/网关别名一律 fail-open 放行（gpt-4o 别名指向新快照）。
func openAIJSONSchemaUnsupportedModel(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	if m == "" {
		return false
	}
	if strings.HasPrefix(m, "gpt-3.5-turbo") && !strings.HasPrefix(m, "gpt-3.5-turbo-instruct") {
		return true
	}
	if strings.HasPrefix(m, "gpt-4-turbo") || strings.HasPrefix(m, "gpt-4o-2024-05-13") {
		return true
	}
	switch m {
	case "gpt-4-0125-preview", "gpt-4-1106-preview", "gpt-4-vision-preview",
		"gpt-4", "gpt-4-0314", "gpt-4-0613", "gpt-4-32k", "gpt-4-32k-0314", "gpt-4-32k-0613":
		return true
	}
	return false
}

// shapeOpenAIJSONSchemaModelGate 把不支持 json_schema 的老 OpenAI 模型的 schema 响应
// 格式降级为 json_object，并在上下文（system 或消息文本）缺 "json" 字样时补一条含
// JSON Schema 的系统提示，规避 JSON mode 的 "JSON" 上下文 400（官方规则与 Bifrost
// downgradeJSONSchemaToJSONObject 同范式）。结构约束不再由文法保证，报 replaceLoss。
func shapeOpenAIJSONSchemaModelGate(req *ir.Request, c *noteCollector) {
	rf := req.ResponseFormat
	if rf == nil || rf.Kind != ir.ResponseFormatSchema || rf.Schema == "" || !openAIJSONSchemaUnsupportedModel(req.Model) {
		return
	}
	hasJSON := false
	for _, b := range req.System {
		if b.Type == ir.BlockText && strings.Contains(strings.ToLower(b.Text), "json") {
			hasJSON = true
			break
		}
	}
	if !hasJSON {
		for _, msg := range req.Messages {
			for _, b := range msg.Content {
				if b.Type == ir.BlockText && strings.Contains(strings.ToLower(b.Text), "json") {
					hasJSON = true
					break
				}
			}
			if hasJSON {
				break
			}
		}
	}
	rf.Kind = ir.ResponseFormatJSON
	if !hasJSON {
		instruction := "Respond with only a valid json object, with no surrounding text or code fences, that conforms to the following JSON Schema" +
			" (" + rf.Name + ").\n\nJSON Schema:\n" + rf.Schema
		next := make([]ir.Block, len(req.System), len(req.System)+1)
		copy(next, req.System)
		req.System = append(next, ir.Block{Type: ir.BlockText, Text: instruction})
	}
	c.replaceLoss("response_format schema", "model "+req.Model+" does not support json_schema structured outputs; downgraded to json_object mode (schema passed via prompt instruction only, schema adherence no longer guaranteed)")
}

// shapeOpenAIResponseSchema 把与工具参数相同的 OpenAI strict 归一与 Python re 正则/
// 布尔 exclusive* 清洗应用到 response_format / text.format 的 json_schema 体上：
// Anthropic output_config.format 入站恒带 strict=true 却允许可选属性，OpenAI 客户端
// 手写的 pattern（\\p{} / (?<name>）与 exclusiveMinimum:true 也会触发上游 400。
func shapeOpenAIResponseSchema(req *ir.Request, c *noteCollector) {
	rf := req.ResponseFormat
	if rf == nil || rf.Kind != ir.ResponseFormatSchema || rf.Schema == "" {
		return
	}
	if rf.Strict != nil && *rf.Strict {
		if sr, serr := schemadialect.StrictOpenAI([]byte(rf.Schema)); serr == nil {
			if sr.Changed {
				rf.Schema = string(sr.Out)
			}
			if sr.NarrowedAdditionalProps {
				c.replaceLoss("response_format schema", "explicit additionalProperties was forced to false to satisfy OpenAI strict mode")
			}
			if sr.Truncated {
				c.drop("response_format schema", "strict schema normalization budget exceeded, deeper subtrees left unnormalized")
			}
		}
	}
	if pr, perr := schemadialect.SanitizeOpenAIToolSchema([]byte(rf.Schema)); perr == nil {
		if pr.Changed {
			rf.Schema = string(pr.Out)
		}
		if pr.DroppedRegex > 0 {
			c.drop("response_format schema", "pattern or patternProperties regex rejected by OpenAI's Python re / strict grammar validator (lookaround, \\p{...} or JS named group) was removed")
		}
		if pr.WidenedAddProps {
			c.replaceLoss("response_format schema", "additionalProperties:false was relaxed to dropped patternProperties schemas so property names matching those rejected regexes stay allowed")
		}
		if pr.DroppedBoolExclusive {
			c.drop("response_format schema", "boolean exclusiveMinimum/exclusiveMaximum:true without a numeric bound cannot be expressed in numeric JSON Schema")
		}
		if pr.Truncated {
			c.drop("response_format schema", "response_format regex sanitizer budget exceeded, deeper subtrees left unnormalized")
		}
	}
}

func (c *noteCollector) put(text string) {
	if c.seen == nil {
		c.seen = map[string]bool{}
	}
	c.seen[text] = true
}

func (c *noteCollector) notes() []string {
	if len(c.seen) == 0 {
		return nil
	}
	out := make([]string, 0, len(c.seen))
	for text := range c.seen {
		out = append(out, text)
	}
	sort.Strings(out)
	return out
}

// MergeNotes 合并多组有损说明，去重后排序。
func MergeNotes(groups ...[]string) []string {
	seen := map[string]bool{}
	for _, g := range groups {
		for _, n := range g {
			seen[n] = true
		}
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]string, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// shapeTools 归一工具 schema，并把 tool_choice 校正到与最终工具集合相容。
func shapeTools(req *ir.Request, caps Capabilities, c *noteCollector) {
	dropServerTools(req, caps, c)
	if c.name == ProtocolAnthropic {
		shapeAnthropicComputerToolVersions(req, c)
	}
	shapeToolNameCharset(req, caps, c)
	enforceToolAllowlist(req, c)
	for i := range req.Tools {
		if req.Tools[i].ServerType != "" {
			// 服务端工具不带我方能理解的参数形状，schema 归一对它无意义，
			// 走一遍只会给它塞上一个空对象 schema 发出去。
			continue
		}
		forceAny := c.name == ProtocolGemini && GeminiForceAnyTool(req.ToolChoice, req.Tools[i].Name)
		shapeToolSchema(&req.Tools[i], caps, c, forceAny)
	}
	shapeToolChoice(req, c)
}

// enforceToolAllowlist 把「只能调这些」的工具白名单落成目标协议能表达的
// 形式：收窄已声明的工具列表（见 ir.Request.AllowlistNarrow）。
//
// 四个出站都没有白名单槽位，不收窄而照原样声明，等于把客户端明令禁止的
// 工具又递了回去：模型随时可能调它，请求里看不出任何异常，客户端也拿不到
// 注记可循。
//
// 排在 dropServerTools 之后、schema 归一之前：被白名单排除的工具压根不会
// 发给上游，它的 schema 形状不再是这一轮的问题，不必白走一遍归一；也排在
// shapeToolChoice 之前，让指名调用的校验对着收窄后的最终工具集合。
//
// 收窄成功不报有损：限制通过「上游看不见别的工具」等价成立。白名单与已声明的
// 非服务端工具全无交集时（R6-R4，Bifrost chat.go:766-772 同规）：保留工具声明
// 但把 tool_choice 落到 none（并清掉 AllowedTools/Raw 防回写旧 allowed_tools），
// 同时报 loss 注记——绝不能保留 required/any 或全量 auto 去反向强迫/放任调用
// 客户端明令排除的工具。
func enforceToolAllowlist(req *ir.Request, c *noteCollector) {
	if !req.ToolChoice.AllowlistApplies() {
		return
	}
	kept, ok := req.AllowlistNarrow()
	if !ok {
		c.put(fmt.Sprintf(
			"could not enforce the tool allowlist of %d name(s): none of them is a declared tool, "+
				"so tool_choice fell back to none to forbid calling excluded tools",
			len(req.ToolChoice.AllowedTools)))
		req.ToolChoice = &ir.ToolChoice{Mode: ir.ToolChoiceNone}
		return
	}
	req.Tools = kept
}

// dropServerTools 在目标协议表达不了服务端工具时把它们整条剔除。
//
// 剔除而不是降级成函数工具：降级后上游会把它当成等客户端回结果的函数，
// 而本服务永远不会回那个结果，对话就停在那里且不报错。剔除的后果是模型
// 少一件工具可用，可见且有说明。
//
// 排在 shapeToolChoice 之前：tool_choice 若正指向被剔除的那一件，
// 剔除后它就指向一个未声明的工具，须由后者降级成 auto。
func dropServerTools(req *ir.Request, caps Capabilities, c *noteCollector) {
	if caps.ServerTools {
		return
	}
	kept := req.Tools[:0]
	for _, t := range req.Tools {
		if t.ServerType == "" {
			kept = append(kept, t)
			continue
		}
		// 字段名带上工具名：说明按字段去重，都写 "tools" 会让声明了两件
		// 服务端工具的请求只报出第一件。
		c.drop(fmt.Sprintf("tools[%s]", t.Name),
			fmt.Sprintf("server-side tool of type %q has no equivalent here", t.ServerType))
	}
	req.Tools = kept
}

func shapeToolSchema(t *ir.Tool, caps Capabilities, c *noteCollector, forceAny bool) {
	raw := strings.TrimSpace(t.Schema)
	// 合法性判定不走 Normalize：方言为空时它直接原样返回，坏字节会一路
	// 送到编码器里炸成不可重试的错。schema 坏了不等于这轮对话没救，
	// 把工具降级成「无参数可调用」比整轮 400 对用户更有用。
	if raw != "" {
		if !json.Valid([]byte(raw)) {
			c.replaceLoss("tool schema", "schema is not valid JSON, replaced with an empty object schema (tool parameter constraints lost)")
			t.Schema = emptyObjectSchema
			return
		}
		// 合法 JSON 但根不是 object（如 [1,2]、"abc"、42）同样不能当对象参数 schema
		// 发给上游：原样替换为空对象壳，但必须报 loss 而非 info（F-05b①）。
		var rootObj map[string]any
		if err := json.Unmarshal([]byte(raw), &rootObj); err != nil || rootObj == nil {
			c.replaceLoss("tool schema", "schema root is not a JSON object, replaced with an empty object schema (tool parameter constraints lost)")
			t.Schema = emptyObjectSchema
			return
		}
	}
	forcedUnionFallback := false
	if c.name == ProtocolGemini && raw != "" && GeminiToolParametersMisfit(c.model, raw) {
		// Gemini 在强制 tool_choice（mode=ANY）下拒收裸根 anyOf/oneOf 的
		// parametersJsonSchema（AI Studio / Vertex 均 400 invalid argument）：
		// 展平成单一 OBJECT 根改走 parameters 槽；无法展平或展平后仍不合格时
		// 退为空 OBJECT 壳。非强制 tool_choice 保持原生 JSON Schema 轨原样直发。
		if forceAny && GeminiBareRootUnion(raw) {
			if flat, changed, ferr := schemadialect.FlattenRootComposition([]byte(raw)); ferr == nil && changed {
				raw = string(flat)
				t.Schema = raw
				forcedUnionFallback = true
				c.rewrite("tool schema", "bare root union tool schema is rejected in parametersJsonSchema under forced tool_choice, flattened into an object parameters schema")
			} else {
				t.Schema = emptyObjectSchema
				c.drop("tool schema", "bare root union tool schema cannot be flattened to an object root under forced tool_choice, replaced with an empty object schema")
				return
			}
		} else {
			// R7-A1：目标支持原生 JSON Schema 槽且检出 OpenAPI misfit（$ref/$defs/const/
			// type 数组等）时，保留 schema 原文交给 EncodeRequest 写 parametersJsonSchema，
			// 不走 OpenAPI 白名单清洗（否则 $ref 会被剥成 {}）。原生槽完整承载约束，不报 loss。
			t.Schema = raw
			return
		}
	}
	if raw == "" {
		// 客户端本就没提供 schema：补空对象壳属兜底，不报有损。
		t.Schema = emptyObjectSchema
		raw = emptyObjectSchema
	} else if filled, ok := fillObjectType(raw); ok {
		// 缺 type 的 schema 在 anthropic 与 gemini 都会被拒。只补 type 而不是
		// 整体换成空对象：原有的 properties 是模型填参的唯一依据，换掉等于
		// 把工具变成无参可调。
		c.rewrite("tool schema", "schema declares no top-level type, filled in as an object")
		t.Schema = filled
		raw = filled
	}

	dialect := caps.SchemaDialect
	if c.name == ProtocolGemini {
		// 空 required:[] 等价于省略（零信息损失），放在 shapeTools 卫生层而非
		// 声明的 SchemaDialect 字面量里，与 fillObjectType / 根组合展平同列。
		dialect.DropEmptyRequired = true
	}
	res, err := schemadialect.Normalize([]byte(raw), dialect)
	if err != nil {
		c.replaceLoss("tool schema", "schema is not valid JSON, replaced with an empty object schema (tool parameter constraints lost)")
		t.Schema = emptyObjectSchema
		return
	}
	if res.Omit {
		if forcedUnionFallback {
			t.Schema = emptyObjectSchema
			return
		}
		// 空 properties 的 parameters 会被本协议拒收，整体省略。
		// 不报有损：没有参数的工具省掉 parameters 没丢任何约束。
		t.Schema = ""
		return
	}
	if res.Changed {
		t.Schema = string(res.Out)
	}
	if res.Truncated {
		c.drop("tool schema", "schema nesting or size exceeds the normalization budget, deeper subtrees replaced with an unconstrained placeholder")
	}
	// 只有被剔除的关键字才是真丢了约束。type 大写化与联合折叠是把同一
	// 约束换个写法，报进有损会让 gemini 的每个带工具请求都带一条说明，
	// 那个字段就再也指不出哪条路由真的削弱了请求。
	if len(res.DroppedKeys) > 0 {
		c.drop("tool schema", "schema keywords not in this protocol's dialect: "+strings.Join(res.DroppedKeys, ", "))
	}
	// Chat Completions 的 parameters 与 Anthropic 的 input_schema 拒收根级
	// oneOf/anyOf/allOf（Responses 与 Gemini 无此限制，R7-A2）。展平为单一 object
	// 根会放宽分支约束（并集 properties + 交集 required），报 info 级 rewrite。
	if forcedUnionFallback && (t.Schema == "" || GeminiToolParametersMisfit(c.model, t.Schema)) {
		t.Schema = emptyObjectSchema
	}
	if c.name == ProtocolChatCompletions || c.name == ProtocolAnthropic {
		if flat, changed, ferr := schemadialect.FlattenRootComposition([]byte(t.Schema)); ferr == nil && changed {
			t.Schema = string(flat)
			c.rewrite("tool schema", "root oneOf/anyOf/allOf composition is not accepted on tool schemas, flattened into a single object schema with unioned properties and intersected required")
		}
	}
	// OpenAI 两系 strict=true 工具要求 additionalProperties:false 且全属性进 required
	// （R7-B1，对齐官方 openai SDK _ensure_strict_json_schema）。可选属性补宽成
	// nullable 属无损等价改写，不报注记；仅当显式 additionalProperties:true/子 schema
	// 被压成 false 时报一次有损。
	if (c.name == ProtocolChatCompletions || c.name == ProtocolResponses) && t.Strict != nil && *t.Strict {
		sr, serr := schemadialect.StrictOpenAI([]byte(t.Schema))
		if serr == nil {
			if sr.Changed {
				t.Schema = string(sr.Out)
			}
			if sr.NarrowedAdditionalProps {
				c.replaceLoss("tool schema", "explicit additionalProperties was forced to false to satisfy OpenAI strict mode")
			}
			if sr.Truncated {
				c.drop("tool schema", "strict schema normalization budget exceeded, deeper subtrees left unnormalized")
			}
		}
	}
	// OpenAI 用 Python re.compile 校验工具参数里的 pattern 与 patternProperties 键：
	// ECMA \p{...} / JS 命名组等 Python re 编译不了的正则在非 strict 也会直接 400 拒收
	// （R7-B4）。strict 与否都跑这一层；跳过 not/条件子树防极性反转。
	if c.name == ProtocolChatCompletions || c.name == ProtocolResponses {
		pr, perr := schemadialect.SanitizeOpenAIToolSchema([]byte(t.Schema))
		if perr == nil {
			isStrictTool := t.Strict != nil && *t.Strict
			if pr.Changed {
				t.Schema = string(pr.Out)
				if isStrictTool {
					// 删坏 patternProperties 键的补偿会把 additionalProperties:false 放宽成子 schema，
					// 破坏 strict 契约（上游 strict 要求每个对象 additionalProperties 恒为布尔 false）。
					// strict 工具在清洗后复检 StrictOpenAI 把对象重新闭合回 false。
					if sr2, serr2 := schemadialect.StrictOpenAI([]byte(t.Schema)); serr2 == nil && sr2.Changed {
						t.Schema = string(sr2.Out)
					}
				}
			}
			if pr.DroppedRegex > 0 {
				c.drop("tool schema", "pattern or patternProperties regex rejected by OpenAI's Python re / strict grammar validator (lookaround, \\p{...} or JS named group) was removed")
			}
			if pr.WidenedAddProps {
				if isStrictTool {
					c.replaceLoss("tool schema", "rejected patternProperties keys were removed without widening additionalProperties away from false so OpenAI strict tool schema remains closed")
				} else {
					c.replaceLoss("tool schema", "additionalProperties:false was relaxed to dropped patternProperties schemas so property names matching those rejected regexes stay allowed")
				}
			}
			if pr.DroppedBoolExclusive {
				c.drop("tool schema", "boolean exclusiveMinimum/exclusiveMaximum:true without a numeric bound cannot be expressed in numeric JSON Schema")
			}
			if pr.Truncated {
				c.drop("tool schema", "tool schema regex sanitizer budget exceeded, deeper subtrees left unnormalized")
			}
		}
	}
}

// fillObjectType 在 schema 顶层缺 type 时谨慎补 object（F-05b②）：
// 仅当根是 JSON 对象、不含任何 type/组合/$ref/not/const/enum 关键字，且确实带有
// 非空 properties 或 required 时才补。纯 anyOf/oneOf/$ref/not 组合根绝不硬塞
// type:"object"（否则会与非对象分支冲突产生永不匹配的 schema）。
func fillObjectType(raw string) (string, bool) {
	obj := map[string]any(nil)
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber() // 补 type 重编码时同样保护 minimum/default 里的 64 位整数精度
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return "", false
	}
	if _, ok := obj["type"]; ok {
		return "", false
	}
	for _, k := range []string{"anyOf", "oneOf", "allOf", "$ref", "not", "const", "enum"} {
		if _, exists := obj[k]; exists {
			return "", false
		}
	}
	hasProps := false
	if props, ok := obj["properties"].(map[string]any); ok && len(props) > 0 {
		hasProps = true
	}
	hasReq := false
	if reqList, ok := obj["required"].([]any); ok && len(reqList) > 0 {
		hasReq = true
	}
	if !hasProps && !hasReq {
		return "", false
	}
	obj["type"] = "object"
	out, err := json.Marshal(obj)
	if err != nil {
		return "", false
	}
	return string(out), true
}

func shapeToolChoice(req *ir.Request, c *noteCollector) {
	if len(req.Tools) == 0 {
		// R6-R2：无剩余工具时 parallel_tool_calls 同样无意义，严格上游（vLLM/企业网关）会拒。
		req.ParallelToolCalls = nil
		if req.ToolChoice == nil {
			return
		}
		// 上游一律回「tool_choice is only allowed when tools are specified」，
		// 且这是不可重试的 400。
		c.drop("tool_choice", "no tools remain in the request")
		req.ToolChoice = nil
		return
	}
	if req.ToolChoice == nil {
		return
	}
	// R6-R3：本族 Raw 不透明 typed 选择器（Mode 留零值）在目标只编码函数工具时，
	// 若原选择器指向非函数工具（web_search/mcp 等被解码丢弃）或幽灵函数名，
	// 原样回写会让上游 400「tool_choice 引用未提供工具」。只对真正会逐字回写
	// Raw 的同族目标做存活检查，清除死引用并记 replaceLoss。
	if req.ToolChoice.Mode == "" && len(req.ToolChoice.Raw) > 0 && req.ToolChoice.RawFamily == c.name {
		if !rawToolChoiceAlive(req.ToolChoice.Raw, req.Tools) {
			c.replaceLoss("tool_choice",
				"typed tool_choice selector has no matching function tool in the final request tools, dropped to avoid upstream 400")
			req.ToolChoice = nil
			return
		}
	}
	if req.ToolChoice.Mode != ir.ToolChoiceTool {
		return
	}
	for _, t := range req.Tools {
		if t.Name == req.ToolChoice.Name {
			return
		}
	}
	// 指向未声明的工具同样是不可重试的 400。降级 auto 而非丢弃：
	// 客户端的意图是「要用工具」，auto 比完全不给保留得更多；但「必须调指定
	// 工具」的保证确实丢了，必须报 loss 让 Strict 拒绝（F-05b③）。
	c.replaceLoss("tool_choice", "the named tool is not declared in this request, downgraded to auto (forced tool constraint lost)")
	req.ToolChoice = &ir.ToolChoice{Mode: ir.ToolChoiceAuto}
}

// rawToolChoiceAlive 判定 Raw typed 选择器指向的函数工具是否仍在最终工具声明里。
// 各出站目前只把 req.Tools 编码成函数工具（Responses 恒写 type:"function"），
// 故只有 type=="function" 且 name 命中存活函数工具才算可安全回写。
func rawToolChoiceAlive(raw json.RawMessage, tools []ir.Tool) bool {
	var sel struct {
		Type string `json:"type"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &sel); err != nil || sel.Type != "function" || sel.Name == "" {
		return false
	}
	for _, t := range tools {
		if t.Name == sel.Name {
			return true
		}
	}
	return false
}

// forcedToolChoice 判断 tool_choice 是否强制模型调工具。
//
// 只有 any 与具名算强制：auto 是「模型自己决定」，none 是「不要调」，
// 两者都不与推理冲突，把它们算进来会无端关掉推理。
func forcedToolChoice(tc *ir.ToolChoice) bool {
	if tc == nil {
		return false
	}
	return tc.Mode == ir.ToolChoiceAny || tc.Mode == ir.ToolChoiceTool
}

// thinkingSurvivesShaping 报告 shapeParams 之后思考配置是否仍然存在。
//
// 它是下面 shapeParams 里两处 `c.drop("thinking", …)` 判定（max_tokens 容不下
// 协议最小推理预算、协议不允许推理与强制工具调用并存）的只读镜像，供诊断侧
// describeThinkingModernLossy 使用。为什么诊断侧要问它：出站编码（如 anthropic
// 的 EncodeRequestLossy）刻意按「原始请求」推导有损说明，以免漏报 shape 降级掉
// 的字段；但「合成了一个思考预算」这条 filled 说明描述的是编码器在 shape 之后
// 的行为——shape 已把 thinking 整块丢掉时根本不会合成，那条 filled 就成了与
// shapeNotes 的 "dropped thinking" 自相矛盾的假阳性（违规则 a）。用这一个判定
// 门控，filled 就只在思考确实活到编码那一步时才报。
//
// 必须与 shapeParams 的两处丢弃条件逐字保持同步：条件漂移会让门控要么漏掉假阳
// （shape 丢了却仍报 filled），要么误杀真阳（shape 没丢却不报）。端到端回归测试
// TestShapedOutThinkingByForcedToolNotReportedAsFilled、
// TestShapedOutThinkingByMinBudgetNotReportedAsFilled 走真实 EncodeRequestLossy
// 路径钉住「shape 丢了就不报 filled」，TestSurvivingThinkingStillReportsFilledBudget
// 钉住「shape 没丢就仍报 filled」，三者合起来是本镜像不漂移的守卫。
func thinkingSurvivesShaping(req *ir.Request, caps Capabilities) bool {
	if !req.Thinking.On() || !caps.Thinking {
		return false
	}
	// 镜像 shapeParams 的「推理与强制工具调用互斥」丢弃条件。
	if caps.ThinkingExcludesForcedTools && forcedToolChoice(req.ToolChoice) {
		return false
	}
	// 镜像 shapeParams 的「max_tokens 容不下最小推理预算」丢弃条件：取协议有效
	// 上限（与 shapeParams 同一个 MaxTokensFor），err 时 hasMax 视为假、不丢，
	// 与 shapeParams 把 err 落成 (0,false) 后跳过该支的行为一致。
	if caps.MinThinkingBudget > 0 {
		effMax, hasMax, err := MaxTokensFor(req.MaxTokens, caps)
		if err == nil && hasMax && effMax-1 < caps.MinThinkingBudget {
			return false
		}
	}
	return true
}

// shapeResponseFormatObjectSchema 保证送进 OpenAI response_format.json_schema.schema、
// Responses text.format.schema 与 Gemini responseSchema 信封的 Schema 是一枚 JSON
// Schema 对象。官方类型契约（OpenAI JSONSchema.schema、Responses
// ResponseFormatTextJSONSchemaConfigParam.schema 与 Anthropic JSONOutputFormatParam.schema
// 均为 Dict[str, object]，Google responseSchema 为 OpenAPI Schema 对象）只收对象根；
// 布尔 / 数字 / 字符串 / 数组 / null 根在 OpenAI 与 Gemini responseSchema 上会触发 400。
// 非 JSON 原文更会让 Chat 与 Responses 编码器在 json.Marshal(json.RawMessage) 处直接报错，
// 整轮转换失败。这里按目标能力回落：支持纯 JSON 模式的目标退到 Kind=ResponseFormatJSON
// 并清空 Schema（Chat/Responses 落 json_object，Gemini 落 responseMimeType=application/json
// 且不带 responseSchema），并用 replaceLoss 显式报结构约束丢失。
// Anthropic（caps.ResponseFormat=false）没有纯 JSON 档，仍由 shapeAnthropicStrictSchemas
// 的既有预检剥离 output_config.format 并注记，不在此重复改写。
func shapeResponseFormatObjectSchema(req *ir.Request, caps Capabilities, c *noteCollector) {
	if !caps.ResponseFormat {
		return
	}
	rf := req.ResponseFormat
	if rf == nil || rf.Kind != ir.ResponseFormatSchema || rf.Schema == "" {
		return
	}
	var obj map[string]any
	err := json.Unmarshal([]byte(rf.Schema), &obj)
	if err == nil && obj != nil {
		return
	}
	rf.Kind = ir.ResponseFormatJSON
	rf.Schema = ""
	why := "response schema root is not a JSON object"
	if err != nil {
		why = "response schema is not valid JSON"
	}
	c.replaceLoss("response_format schema", why+"; downgraded to plain JSON mode on a target that supports it (schema constraint no longer enforced)")
}

// shapeParams 解开参数互斥并套上数量上限。
func shapeParams(req *ir.Request, caps Capabilities, c *noteCollector) {
	thinkingOn := req.Thinking.On() && caps.Thinking

	// 预算必须低于 max_tokens：推理预算是从输出上限里划出来的，两者相等
	// 意味着留给回答本身的 token 为零。客户端同时给出两个数字时它们可能
	// 冲突（合法的入站形状），原样出站会拿到不可重试的 400——换目标也无用。
	//
	// 夹紧预算而不是抬 max_tokens：max_tokens 是客户端对成本与响应长度的
	// 约束，抬它是替客户端花钱，还会让「我只要 4096 个 token」回出更长的
	// 内容。预算只是「想多久」，调小它只降质量。
	//
	// 排在关掉 thinking 之前：夹后的值可能低于协议下限，那时应当落到关掉
	// 那一支。反过来先关后夹会漏掉这条路径。
	// 取协议的有效上限而非客户端给的那个数：客户端不给 max_tokens 时
	// 编码器随后会补上 DefaultMaxTokens（anthropic 是 4096），而那一步在
	// 整形之后。只看 req.MaxTokens 会让「不给 max_tokens + 大 budget」这条
	// 路径整个逃过夹紧，出站成 max_tokens=4096 / budget=60000，
	// 拿到上游 400 budget_tokens must be less than max_tokens——
	// 参数错误不可重试，且归因指向上游而不是我们。
	effMax, hasMax, err := MaxTokensFor(req.MaxTokens, caps)
	if err != nil {
		// 协议要求 max_tokens 却没配默认值，这是配置缺陷而非请求问题。
		// 整形阶段不报错（本函数只返回说明），留给编码器那一处报同一个错。
		effMax, hasMax = 0, false
	}

	if thinkingOn && hasMax && req.Thinking.BudgetTokens >= effMax {
		was := req.Thinking.BudgetTokens
		req.Thinking.BudgetTokens = effMax - 1
		c.rewrite("thinking.budget_tokens", fmt.Sprintf(
			"%d is not below max_tokens %d, clamped to %d",
			was, effMax, req.Thinking.BudgetTokens))
	}

	// F-03：客户端显式给了 (0, MinThinkingBudget) 区间的小预算（如 500）。
	// 此前只查上限与 max_tokens-1 下限，漏掉 budget_tokens 自身低于协议
	// 下限的情况，原样写出必吃上游 400。先抬到下限；若抬后不满足
	// budget < max_tokens（或抬前已无空间），由紧随其后的下限冲突分支
	// 关掉 thinking。负预算（如 Gemini -1 自动档）不在此列。
	if thinkingOn && caps.MinThinkingBudget > 0 &&
		req.Thinking.BudgetTokens > 0 && req.Thinking.BudgetTokens < caps.MinThinkingBudget {
		was := req.Thinking.BudgetTokens
		req.Thinking.BudgetTokens = caps.MinThinkingBudget
		c.rewrite("thinking.budget_tokens", fmt.Sprintf(
			"%d is below this protocol's minimum reasoning budget %d, raised to minimum",
			was, caps.MinThinkingBudget))
	}

	if thinkingOn && caps.MinThinkingBudget > 0 && hasMax &&
		effMax-1 < caps.MinThinkingBudget {
		// 预算必须同时低于 max_tokens 且不低于协议下限，两个约束在
		// max_tokens 过小时无解。关掉 thinking 保住这一轮，
		// 而不是发一个注定被拒的请求。
		c.drop("thinking", "max_tokens leaves no room for this protocol's minimum reasoning budget")
		req.Thinking = nil
		thinkingOn = false
	}

	if thinkingOn && caps.ThinkingExcludesForcedTools && forcedToolChoice(req.ToolChoice) {
		// 关推理而不是降级工具约束：降级约束的故障不可见，上游会正常回一段
		// 文本，调用方以为模型自己决定不调工具。
		//
		// 这一步必须排在采样参数互斥之前：关了推理，temperature / top_p 就不
		// 再需要剥离。顺序反了会先白丢采样参数，再把推理也关掉——两样都没了，
		// 而实际上只该丢一样。
		c.drop("thinking", "reasoning cannot be combined with a forced tool choice")
		req.Thinking = nil
		thinkingOn = false
	}

	if thinkingOn && caps.ThinkingExcludesSampling {
		if req.Temperature != nil || req.TopP != nil {
			c.drop("temperature/top_p", "sampling parameters must be absent while reasoning is enabled")
			req.Temperature = nil
			req.TopP = nil
		}
		// 非 adaptive-only 的 Claude 代际（4.5/4.6 等）在 thinking 开启时
		// 连 top_k 也拒收（上游 400：top_k is not allowed when thinking is enabled）。
		// adaptive-only 模型的 top_k 已由 shapeAnthropicAdaptiveSampling 处理，
		// 这里只补 thinkingOn 门控且未提前剥过 top_k 的模型；未识别模型 fail-open。
		if req.TopK != nil {
			m := strings.ToLower(req.Model)
			if anthropicFamilyRecognized(m) && !anthropicAdaptiveOnlyModel(m) {
				req.TopK = nil
				c.drop("top_k", fmt.Sprintf("model %s does not allow top_k while thinking is enabled (allowed: top_p 0.95-1, temperature 1, no top_k)", req.Model))
			}
		}
	}

	// 取值范围夹紧排在采样参数互斥之后：那一支会把 temperature 整个剥掉，
	// 剥掉之后没有值可夹。顺序反了会先夹一个马上要被丢弃的值，白报一条说明。
	//
	// 夹紧而不是拒请求：目标协议是调度层选的，客户端按 OpenAI 习惯发
	// temperature 1.5 是合法入站，它无从预知这一跳会落到 Anthropic。
	// 拒掉等于把调度的内部选择变成客户端的错误。夹紧会改变输出的随机性，
	// 所以报一条有损说明让调用方看得见。
	if caps.MaxTemperature > 0 && req.Temperature != nil {
		// 下界 0 与上界同出一处证据：上游 400 原文是 range: 0..1，
		// 两端都在这句话里，所以不另设一个能力位。
		switch {
		case *req.Temperature > caps.MaxTemperature:
			was := *req.Temperature
			v := caps.MaxTemperature
			req.Temperature = &v
			c.rewrite("temperature", fmt.Sprintf(
				"%g exceeds this protocol's maximum %g, clamped", was, caps.MaxTemperature))
		case *req.Temperature < 0:
			was := *req.Temperature
			v := 0.0
			req.Temperature = &v
			c.rewrite("temperature", fmt.Sprintf(
				"%g is below this protocol's minimum 0, clamped", was))
		}
	}

	// top_p（核采样概率阈值）在四个协议里同为闭区间 [0, 1]：它是「累计概率质量」
	// 的截断点，语义上不可能超过 1，负值同样无意义。Anthropic 上游 400 原文
	// top_p: range: 0..1（与 temperature 同源）；OpenAI Chat/Responses 与 Gemini
	// 同样拒收 top_p>1（Bedrock Anthropic 文档 top_p min 0 max 1、LibreChat
	// model_specs 标明 nucleus sampling 0-1）。与 temperature 不同：temperature
	// 上限各家不一（OpenAI/Gemini 到 2），故按 caps.MaxTemperature 分协议；top_p
	// 上限四家恒为 1，无需能力位，统一夹紧。客户端按某些兼容端点习惯发 top_p 1.5
	// 是合法入站，被调度到任一族都会换不可重试的 400——夹紧到边界保住请求，随机性
	// 变化由有损注记报出。显式 0 合法（贪婪核采样），与缺席（nil）语义不同，只在
	// 超界时改写指针值，不动 0 与区间内取值。
	if req.TopP != nil {
		switch {
		case *req.TopP > 1.0:
			was := *req.TopP
			v := 1.0
			req.TopP = &v
			c.rewrite("top_p", fmt.Sprintf(
				"%g exceeds the nucleus-sampling maximum 1, clamped", was))
		case *req.TopP < 0:
			was := *req.TopP
			v := 0.0
			req.TopP = &v
			c.rewrite("top_p", fmt.Sprintf(
				"%g is below the nucleus-sampling minimum 0, clamped", was))
		}
	}

	// presence_penalty / frequency_penalty 的官方合法闭区间在 OpenAI 与 Gemini
	// 上同为 [-2.0, 2.0]（OpenAI completion_create_params.py「Number between
	// -2.0 and 2.0」，google-genai types.py「Valid values can range from [-2.0,
	// 2.0]」）。超界值原样写出只会换上游 400。只在目标真正承载 penalty
	// （caps.Penalties）时夹紧并注记：不承载的目标由既有 dropped 注记剥离；
	// Gemini 3.6+/4.x 的 penalty 门控（shapeGeminiPenaltyParamGate）已排在
	// shapeParams 之前，剥掉的值不会在这里再白报一条夹紧说明。
	if caps.Penalties {
		for _, p := range []struct {
			field string
			ptr   **float64
		}{{"presence_penalty", &req.PresencePenalty}, {"frequency_penalty", &req.FrequencyPenalty}} {
			if *p.ptr == nil {
				continue
			}
			v := **p.ptr
			switch {
			case v > 2.0:
				clamped := 2.0
				*p.ptr = &clamped
				c.rewrite(p.field, fmt.Sprintf("%g exceeds this protocol's maximum 2.0, clamped", v))
			case v < -2.0:
				clamped := -2.0
				*p.ptr = &clamped
				c.rewrite(p.field, fmt.Sprintf("%g is below this protocol's minimum -2.0, clamped", v))
			}
		}
	}

	if caps.MaxStopSequences > 0 && len(req.StopSequences) > caps.MaxStopSequences {
		c.drop("stop_sequences", fmt.Sprintf("at most %d stop sequences", caps.MaxStopSequences))
		req.StopSequences = req.StopSequences[:caps.MaxStopSequences]
	}
}

// shapeBlankStopSequences 剔除空串或纯空格/制表符停止序列，对所有出站目标生效。
// LiteLLM AnthropicConfig._map_stop_sequences 明确记录 Anthropic 不接受纯空白
// stop sequence（drop_params=True 时过滤 isspace 项）；OpenAI stop 标量空串在
// decodeStop 同样按未设置处理，空串/纯空白项在上游要么被判参数不合法、要么不承载
// 任何停止边界。保留含非空白字符的原串，仅剔除空串或纯空格/制表符串（保留 "\n\n"
// 等合法换行边界序列），全空时省略停止序列字段。
//
// 本步排在 shapeParams 的数量上限之前：chat/gemini 有条数上限，若先截断再剔空白，
// 一条无意义的空白项会挤占配额、把客户端真正关心的有效序列静默截掉。
func shapeBlankStopSequences(req *ir.Request, c *noteCollector) {
	if len(req.StopSequences) == 0 {
		return
	}
	kept := make([]string, 0, len(req.StopSequences))
	dropped := 0
	for _, s := range req.StopSequences {
		if s == "" || strings.Trim(s, " \t") == "" {
			dropped++
			continue
		}
		kept = append(kept, s)
	}
	if dropped == 0 {
		return
	}
	c.drop("stop_sequences", fmt.Sprintf(
		"empty or space/tab-only stop sequences carry no stopping boundary; removed %d blank stop sequence(s) before applying the protocol's stop-sequence limit", dropped))
	if len(kept) == 0 {
		req.StopSequences = nil
		return
	}
	req.StopSequences = kept
}

// shapeSystem 把系统提示折成本协议能承载的形态。
//
// 清空块对所有协议生效。折成单一字符串只对 SystemAsText 的协议生效：
// 那些协议的编码器只会取文本块，非文本块会被静默吃掉——客户端放在
// system 里的截图就这样消失了。
func shapeSystem(req *ir.Request, caps Capabilities, c *noteCollector) {
	// 空或纯空白文本块先清掉，与协议无关：写出 system:[{"type":"text"}]、
	// 空字符串或纯空白块会被上游拒收（Anthropic 对纯空白 system 也回 400），
	// 而这类块本身不承载有效信息，清掉不算有损。
	kept := req.System[:0]
	for _, b := range req.System {
		if b.Type == ir.BlockText && strings.TrimSpace(b.Text) == "" {
			continue
		}
		kept = append(kept, b)
	}
	req.System = kept
	if len(req.System) == 0 {
		req.System = nil
		return
	}
	if !caps.SystemAsText {
		return
	}
	parts := make([]string, 0, len(req.System))
	cacheCtl := ""
	cacheTTL := ""
	for _, b := range req.System {
		switch {
		case b.Type == ir.BlockText:
			if b.Text != "" {
				parts = append(parts, b.Text)
			}
		case b.Type.IsMedia():
			c.rewrite("system media", "system prompts carry text only, attachment described in words instead")
			parts = append(parts, DowngradeMedia(b).Text)
		default:
			c.drop(string(b.Type)+" blocks in system", "system prompts carry text only")
		}
		if b.CacheCtl != "" {
			cacheCtl = b.CacheCtl
			cacheTTL = b.CacheTTL
		}
	}
	if len(parts) == 0 {
		// 空 system 不写字段：写出空字符串或空 parts 数组会被部分上游拒收。
		req.System = nil
		return
	}
	// 折成一块并以空行分隔：编码器的 joinText 无分隔拼接，
	// 分隔符必须在这里就写进文本，否则相邻两段会粘成一句。
	req.System = []ir.Block{{
		Type:     ir.BlockText,
		Text:     strings.Join(parts, "\n\n"),
		CacheCtl: cacheCtl,
		CacheTTL: cacheTTL,
	}}
}

// shapeChatSystemBlockBoundary 把 Chat Completions 的系统提示整成上游收得下的形态。
//
// 其一，OpenAI 的 system/developer 消息 content parts 只认 text（官方 SDK
// ChatCompletionSystemMessageParam.content 的元素仅 ChatCompletionContentPartTextParam）。
// 系统提示里的图片等媒体块若照编成 image_url part，会被上游按非法 content type 拒整轮
// （400），而请求里看不出真因。与 shapeSystem 对 SystemAsText 协议同口径：媒体降级成
// 说明性文本并留 rewrite 注记，而不是静默递一个必败的形状。
//
// 其二，防止多段纯文本系统提示被 encodeContent 无分隔拼成一句：仅当全部为无 OpenAI
// 显式缓存断点的纯文本块时，以空行合并为单块，与 shapeSystem 的 "\n\n" 分隔口径一致。
// 含显式断点的多块在出站本就展开为独立 part，不合并以免丢块结构与断点。
func shapeChatSystemBlockBoundary(req *ir.Request, c *noteCollector) {
	if req == nil || len(req.System) == 0 {
		return
	}
	for i, b := range req.System {
		if b.Type.IsMedia() {
			c.rewrite("system media", "system prompts carry text only, attachment described in words instead")
			req.System[i] = DowngradeMedia(b)
		}
	}
	if len(req.System) < 2 {
		return
	}
	parts := make([]string, len(req.System))
	for i, b := range req.System {
		if b.Type != ir.BlockText || b.PromptCacheBreakpoint != "" {
			return
		}
		parts[i] = b.Text
	}
	req.System = []ir.Block{{
		Type: ir.BlockText,
		Text: strings.Join(parts, "\n\n"),
	}}
}

// budgetCache 把缓存断点裁到协议上限内。
//
// 只裁不加：主动注入断点需要知道模型的缓存最小 token 数与计费策略，
// 那属于上游配置层的知识，不在 codec 的职责范围。
func budgetCache(req *ir.Request, caps Capabilities, c *noteCollector) {
	if caps.CacheBreakpoints <= 0 {
		// 不支持断点的协议由 DescribeLossy 统一报，避免同一件事报两条。
		return
	}
	if c.name == ProtocolAnthropic {
		alignTopCacheTTLWithLastBlock(req, c)
	}
	// 顶层 cache_control 的自动缓存断点同样占用 4 个断点槽位之一（官方
	// prompt caching 规则：与块级混用时占 4 槽之一，4 块级已满再叠加会 400）。
	// 保留顶层糖，从块级断点预算中预扣 1 个槽位。
	budget := caps.CacheBreakpoints
	if req.TopCacheCtl != "" {
		budget--
	}
	if budget < 0 {
		budget = 0
	}
	marked := collectCacheMarks(req)
	excess := len(marked) - budget
	if excess <= 0 {
		return
	}
	// 从最靠前的开始丢：靠后的断点覆盖更长的前缀，命中时省得更多。
	for i := 0; i < excess; i++ {
		*marked[i] = ""
	}
	c.drop("cache_control", fmt.Sprintf("at most %d cache breakpoints, earliest ones dropped", caps.CacheBreakpoints))
}

func normCacheTTL(ttl string) string {
	if ttl == "" {
		return "5m"
	}
	return ttl
}

// alignTopCacheTTLWithLastBlock 处理官方自动缓存边界规则：顶层 cache_control 的自动
// 断点落在最后一个可缓存块上，若该块已有同 TTL 显式断点则自动缓存为 no-op；若 TTL 不同
// 上游直接返回 400。把末块显式断点的 TTL 对齐到顶层 TTL，既不删任何断点又消掉 400。
func alignTopCacheTTLWithLastBlock(req *ir.Request, c *noteCollector) {
	if req.TopCacheCtl == "" {
		return
	}
	topTTL := normCacheTTL(req.TopCacheTTL)
	for mi := len(req.Messages) - 1; mi >= 0; mi-- {
		blocks := req.Messages[mi].Content
		for bi := len(blocks) - 1; bi >= 0; bi-- {
			b := &blocks[bi]
			switch b.Type {
			case ir.BlockText:
				if b.Text == "" {
					continue
				}
			case ir.BlockImage, ir.BlockDocument, ir.BlockToolUse, ir.BlockToolResult:
			default:
				// thinking / 不可缓存媒体等不作自动缓存断点目标，按官方规则向前回溯。
				continue
			}
			if b.CacheCtl == "" {
				return
			}
			if normCacheTTL(b.CacheTTL) != topTTL {
				b.CacheTTL = topTTL
				c.rewrite("cache_control", fmt.Sprintf(
					"aligned trailing block cache_control ttl to %s to match the top-level automatic cache_control ttl (mismatched TTLs return HTTP 400; same TTL makes automatic caching a no-op)", topTTL))
			}
			return
		}
	}
}

// collectCacheMarks 按出现顺序收集所有带断点的块，返回可写指针。
// 顺序与 anthropic 请求体的序列化顺序一致（tools → system → messages）：
// 预算裁剪从最靠前的开始丢，靠后的断点覆盖更长的前缀，命中时省得更多。
func collectCacheMarks(req *ir.Request) []*string {
	var out []*string
	for i := range req.Tools {
		if req.Tools[i].CacheCtl != "" {
			out = append(out, &req.Tools[i].CacheCtl)
		}
	}
	walk := func(blocks []ir.Block) {
		for i := range blocks {
			if blocks[i].CacheCtl != "" {
				out = append(out, &blocks[i].CacheCtl)
			}
			if blocks[i].ToolResult != nil {
				for j := range blocks[i].ToolResult.Content {
					nested := &blocks[i].ToolResult.Content[j]
					if nested.CacheCtl != "" {
						out = append(out, &nested.CacheCtl)
					}
				}
			}
		}
	}
	walk(req.System)
	for i := range req.Messages {
		walk(req.Messages[i].Content)
	}
	return out
}
