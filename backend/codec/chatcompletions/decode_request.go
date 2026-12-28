package chatcompletions

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// DecodeRequest 把 /chat/completions 请求体解成 IR。
func DecodeRequest(body []byte) (*ir.Request, error) {
	var w wireRequest
	if err := json.Unmarshal(body, &w); err != nil {
		return nil, badRequest(fmt.Sprintf("malformed request body: %v", err))
	}
	if w.Model == "" {
		return nil, badRequest("model is required")
	}

	out := &ir.Request{
		Model:       w.Model,
		Temperature: w.Temperature,
		TopP:        w.TopP,
		Stream:      w.Stream,
	}
	// 客户端要不要那一帧单独的 usage。给了 stream_options 但没写
	// include_usage 是明确的 false（JSON 零值就是它的语义），
	// 与压根没给 stream_options 不同。
	if w.StreamOptions != nil {
		inc := w.StreamOptions.IncludeUsage
		out.IncludeUsage = &inc
		// 混淆开关三态透传：没提保持 nil，出站不替客户端造键。
		out.IncludeObfuscation = w.StreamOptions.IncludeObfuscation
	}
	// max_completion_tokens 是新写法，同时出现时以它为准。记下客户端用的
	// 是哪个键名：旧键官方已废弃且不兼容 o 系推理模型，同族往返时原键名
	// 带回，不在客户端背后换写。
	if w.MaxCompletionTokens != nil {
		out.MaxTokens = *w.MaxCompletionTokens
		out.MaxCompletionKey = true
	} else if w.MaxTokens != nil {
		out.MaxTokens = *w.MaxTokens
	}

	stop, err := decodeStop(w.Stop)
	if err != nil {
		return nil, badRequest(fmt.Sprintf("stop: %v", err))
	}
	out.StopSequences = stop

	seenConversation := false
	var legacy legacyFunctionCalls
	for i, m := range w.Messages {
		if err := appendMessage(out, m, &seenConversation, &legacy); err != nil {
			return nil, badRequest(fmt.Sprintf("messages[%d]: %v", i, err))
		}
	}
	// Chat 的 role:"tool" 结果消息本身不带工具类型：按全史 custom 调用的 tool_call_id
	// 反查回填 ToolResult.Kind，否则转 Responses 时 custom 结果被错配成
	// function_call_output，转 Anthropic/Gemini 时也漏报 custom 结果降级注记
	//（对齐 LiteLLM custom_tool_call_ids 反查；后扫描同时容忍乱序到达的畸形历史）。
	customCallIDs := map[string]bool{}
	for _, m := range out.Messages {
		for _, b := range m.Content {
			if b.Type == ir.BlockToolUse && b.ToolUse != nil &&
				b.ToolUse.Kind == ir.ToolCustom && b.ToolUse.ID != "" {
				customCallIDs[b.ToolUse.ID] = true
			}
		}
	}
	for mi := range out.Messages {
		for bi := range out.Messages[mi].Content {
			b := &out.Messages[mi].Content[bi]
			if b.Type == ir.BlockToolResult && b.ToolResult != nil &&
				b.ToolResult.Kind == "" && customCallIDs[b.ToolResult.ToolUseID] {
				b.ToolResult.Kind = ir.ToolCustom
			}
		}
	}

	for _, t := range w.Tools {
		if t.Type != "" && t.Type != "function" {
			// 同 responses：静默跳过让客户端无从分辨「声明被丢」与
			// 「模型不愿调」。空 type 是省略写法，等同 function，不出说明。
			// 点名优先 function.name（兼容 type 与 function 槽并给的写法）；
			// 官方 custom 声明的名字在嵌套 custom.name，function 槽为空，
			// 回落到它，注记才指得出被丢的是哪一件（否则恒为 skipped tool ""）。
			name := t.Function.Name
			if name == "" && t.Custom != nil {
				name = t.Custom.Name
			}
			out.DecodeNotes = append(out.DecodeNotes, fmt.Sprintf(
				"skipped tool %q: unsupported type %q", name, t.Type))
			continue
		}
		out.Tools = append(out.Tools, ir.Tool{
			Name:        t.Function.Name,
			Description: t.Function.Description,
			Schema:      string(t.Function.Parameters),
			Strict:      t.Function.Strict,
		})
	}
	choice, err := decodeToolChoice(w.ToolChoice, &out.DecodeNotes)
	if err != nil {
		return nil, badRequest(fmt.Sprintf("tool_choice: %v", err))
	}
	out.ToolChoice = choice
	// 废弃形态折进现代槽位：functions 条目就是扁平的 {name,description,
	// parameters}；function_call 的 none/auto/{"name":...} 与 tool_choice
	// 同值集。现代键已给时现代键胜出（官方语义 tools 取代 functions）。
	for i, f := range w.Functions {
		var fd struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Parameters  json.RawMessage `json:"parameters"`
		}
		if err := json.Unmarshal(f, &fd); err != nil {
			// 与现代 tools 路径、responses 兄弟同口径：静默跳过的症状是「模型
			// 声称没有这个工具」，而客户端从响应里看不出是自己声明被丢还是模型
			// 不愿调，因此留一条说明。废弃形态不是可以悄悄吞掉声明的理由。
			out.DecodeNotes = append(out.DecodeNotes, fmt.Sprintf(
				"skipped functions[%d]: malformed legacy function declaration (%v)", i, err))
			continue
		}
		if fd.Name == "" {
			out.DecodeNotes = append(out.DecodeNotes, fmt.Sprintf(
				"skipped functions[%d]: legacy function declaration with no name", i))
			continue
		}
		out.Tools = append(out.Tools, ir.Tool{
			Name: fd.Name, Description: fd.Description, Schema: string(fd.Parameters),
		})
	}
	if out.ToolChoice == nil && len(w.FunctionCall) > 0 {
		fc, err := decodeToolChoice(w.FunctionCall, &out.DecodeNotes)
		if err != nil {
			return nil, badRequest(fmt.Sprintf("function_call: %v", err))
		}
		out.ToolChoice = fc
	}

	out.PresencePenalty = w.PresencePenalty
	out.FrequencyPenalty = w.FrequencyPenalty
	out.Seed = w.Seed
	out.Candidates = w.N
	out.LogProbs = w.LogProbs
	out.TopLogProbs = w.TopLogProbs
	out.LogitBias = w.LogitBias
	out.ServiceTier = w.ServiceTier
	out.PromptCacheKey = w.PromptCacheKey
	out.ParallelToolCalls = w.ParallelToolCalls
	// store 收进 IR 只为可见与可报：本服务对上游一律不留存，出站不回写，
	// 客户端显式 store:true 的留存意图由 DescribeLossy 报出（同 responses）。
	out.Store = w.Store
	out.Verbosity = w.Verbosity
	out.SafetyIdentifier = w.SafetyIdentifier
	// 显式 null 等同没给：不归一的话出站会多一个上游解不动的 null 键，
	// 诊断也会误报（len>0 而值是 "null"）。
	if string(w.Moderation) != "null" {
		out.Moderation = w.Moderation
	}
	if string(w.PromptCacheOptions) != "null" {
		out.PromptCacheOptions = w.PromptCacheOptions
	}
	// prompt_cache_retention 是 string 标量，JSON null 由 encoding/json 自动归零，
	// 无需上面 RawMessage 那种显式 null 判定。
	out.PromptCacheRetention = w.PromptCacheRetention
	respFormat, err := decodeResponseFormat(w.ResponseFormat)
	if err != nil {
		return nil, badRequest(fmt.Sprintf("response_format: %v", err))
	}
	out.ResponseFormat = respFormat

	// chat 一族专属四维：同族往返靠它们，跨族损耗由 DescribeLossy 报出。
	out.Modalities = w.Modalities
	// voice 官方两形态（内置名 string / 自定义 {id} 对象），归一成 string：
	// 两种写法语义等价，IR 与回写只留一种。
	if w.Audio != nil {
		ao := &ir.AudioOut{Format: w.Audio.Format}
		var v string
		if err := json.Unmarshal(w.Audio.Voice, &v); err == nil {
			ao.Voice = v
		} else {
			var obj struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(w.Audio.Voice, &obj); err == nil {
				ao.Voice = obj.ID
			}
		}
		out.AudioOut = ao
	}
	// 显式 null 等同没给（stop/tool_choice 同款先例）。
	if string(w.Prediction) != "null" {
		out.Prediction = w.Prediction
	}
	if string(w.WebSearchOptions) != "null" {
		out.WebSearchOptions = w.WebSearchOptions
	}

	if w.ReasoningEffort != "" {
		// "none" 是明确关闭，不是一个强度档位：带着它当 Effort 传下去，
		// 出站会把它折成某个真实档位，等于把关闭请求变成开启。
		if w.ReasoningEffort == effortNone {
			out.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOff()}
		} else {
			out.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), Effort: w.ReasoningEffort}
		}
	}
	// metadata 是官方文档维度（16 对键值，随响应回显）：整条丢掉等于客户端
	// 的关联数据再也回不来。进 ClientMetadata 而不是 Metadata：后者只承载
	// user_id 且被翻译成各协议的用户标识字段（见 ir.Request.ClientMetadata
	// 注释），混在一起会让 user_id 作为普通元数据再发一遍。
	out.ClientMetadata = w.Metadata
	if w.User != "" {
		out.Metadata = map[string]string{"user_id": w.User}
	}
	return out, nil
}

// inlineSystemReminderBlocks 把会话中段的 system/developer 文本块包进
// <system-reminder> 标签；纯空白文本块丢弃避免空壳标签，非文本块原样保留。
func inlineSystemReminderBlocks(blocks []ir.Block) []ir.Block {
	out := make([]ir.Block, 0, len(blocks))
	for _, b := range blocks {
		if b.Type == ir.BlockText {
			if strings.TrimSpace(b.Text) == "" {
				continue
			}
			b.Text = "<system-reminder>\n" + b.Text + "\n</system-reminder>"
		}
		out = append(out, b)
	}
	return out
}

// legacyFunctionCalls 追踪请求历史里的废弃 function_call（无原生 id）。
// 解码期按 codec.SynthToolID 合成配对 id（与响应侧 DecodeResponse、gemini
// 入站 functionCall 的合成同规），role:"function" 结果消息按函数名 FIFO 认领。
// 废弃形态没有 tool_call_id：不合成则调用带空 id 出站（chat/anthropic/
// responses 上游必填调用 id，400），结果也无处配对、被当孤儿降级。
type legacyFunctionCalls struct {
	seq     int
	pending []legacyFunctionCall
}

type legacyFunctionCall struct {
	name string
	id   string
}

// answer 按函数名认领最早一个未应答的废弃调用；name 为空时不限名字。
// 找不到返回空串：结果成孤儿，由 ir.Sanitize 降级成文本并注记，内容不丢。
func (l *legacyFunctionCalls) answer(name string) string {
	for i := range l.pending {
		if name == "" || l.pending[i].name == name {
			id := l.pending[i].id
			l.pending = append(l.pending[:i], l.pending[i+1:]...)
			return id
		}
	}
	return ""
}

// appendMessage 把一条 wire 消息并入 IR。
//
// 本协议把系统提示、工具结果都表达为消息，而 IR 分别放在 System 字段与
// 消息内的块，因此这里是一对多的展开而非逐条映射。
func appendMessage(out *ir.Request, m wireMessage, seenConversation *bool, legacy *legacyFunctionCalls) error {
	switch m.Role {
	case roleSystem, roleDeveloper:
		blocks, err := decodeContent(m.Content)
		if err != nil {
			return err
		}
		// 仅会话开始前的连续 system/developer 消息上提为顶层系统提示。
		// 会话中段（已有 user/assistant/tool 回合之后）的 system/developer
		// 若并入 req.System，会被出站编码器重排到整个 prompt 最前：既颠倒
		// 指令与历史的作用顺序，又使其后的缓存前缀失效。改为按原位置内联
		// 成 <system-reminder> 文本块放进 user 回合（与 Bifrost 一致）。
		if !*seenConversation {
			out.System = append(out.System, blocks...)
			// 系统消息的发送者名（messages[].name）随上提单独收下：System 是
			// 块列表没有名字槽位，不收则同族往返静默丢、跨族丢损也无从计数。
			// 合并后的系统提示只有一个名字槽位，保第一个；后续不同的名字无处
			// 安放，由解码注记报出（名字是参与者标识，不回显具体值）。
			if m.Name != "" {
				if out.SystemName == "" {
					out.SystemName = m.Name
				} else if out.SystemName != m.Name {
					out.DecodeNotes = append(out.DecodeNotes,
						"dropped an additional sender name on a leading system message: the merged system prompt carries a single sender name, only the first is kept")
				}
			}
			return nil
		}
		wrapped := inlineSystemReminderBlocks(blocks)
		if len(wrapped) == 0 {
			return nil
		}
		out.Messages = append(out.Messages, ir.Message{
			Role:    ir.RoleUser,
			Name:    m.Name,
			Content: wrapped,
		})
		return nil
	}
	*seenConversation = true

	switch m.Role {
	case roleTool, roleFunction:
		blocks, err := decodeContent(m.Content)
		if err != nil {
			return err
		}
		// 工具结果在本协议是独立的 tool 消息，IR 里是 user 消息中的一个块。
		// 紧邻的多条 tool 消息合并进同一条 user 消息，与 Anthropic 的形态一致。
		//
		// 本协议没有失败标记字段，失败态是我们出站时写进正文的前缀，
		// 这里认回来：不认的话换目标重试时模型会把失败当成功。
		blocks, isErr := codec.AdoptToolResultError(blocks)
		// 客户端/LiteLLM 可能在 tool_call_id 上带 __thought__ 签名后缀：
		// 必须与 tool_use.id 同样剥净，否则配对键和 functionResponse.id 都被污染。
		toolUseID := cleanThoughtCallID(m.ToolCallID)
		sender := m.Name
		if m.Role == roleFunction {
			// 废弃 function 结果消息没有 tool_call_id：按函数名认领解码期
			// 合成 id 的最近未应答废弃调用（FIFO，与 gemini 入站
			// functionResponse 按名配合同规）。认领不到留空 id，由
			// ir.Sanitize 降级成文本并注记，内容不丢。
			toolUseID = legacy.answer(m.Name)
			// 这里的 name 是函数名不是发送者名：不能落进消息级 Name，
			// 否则函数名被伪造成参与者身份，还会挡住相邻同角色合并。
			sender = ""
		}
		block := ir.Block{Type: ir.BlockToolResult, ToolResult: &ir.ToolResult{
			ToolUseID: toolUseID,
			Content:   blocks,
			IsError:   isErr,
		}}
		if n := len(out.Messages); n > 0 && out.Messages[n-1].Role == ir.RoleUser &&
			onlyToolResults(out.Messages[n-1].Content) {
			out.Messages[n-1].Content = append(out.Messages[n-1].Content, block)
			return nil
		}
		out.Messages = append(out.Messages, ir.Message{
			Role:    ir.RoleUser,
			Name:    sender,
			Content: []ir.Block{block},
		})
		return nil

	case roleAssistant:
		blocks, err := decodeAssistantContent(m.Content)
		if err != nil {
			return err
		}
		// 消息级标注落到最后一个文本块：IR 的引用挂块上，本协议挂消息上。
		// 这是入站请求历史解码（客户端 → IR），没有响应侧注记通道；挂不上的
		// 引用数在此忽略——请求历史的引用损耗由出站编码侧 DescribeLossy 统一
		// 报出，与响应解码侧（decode_stream.go）的 DroppedCitationsNote 分账。
		blocks, _ = attachCitations(blocks, decodeAnnotations(m.Annotations))
		// 拒绝正文是独立槽位：官方在拒绝时把 content 置 null、正文放
		// refusal。不读会让历史里的拒绝变成一条空消息，模型看不到自己
		// 拒绝过，可能被同样的追问绕过。
		if m.Refusal != "" {
			blocks = append(blocks, ir.Block{Type: ir.BlockRefusal, Text: m.Refusal})
		}
		// 推理内容排在正文之前：这是各家推理模型的实际输出顺序，
		// 转成 Anthropic 时 thinking 块也必须在 text 块之前。
		if tb := chatThinkingBlocks(&m); len(tb) > 0 {
			blocks = append(tb, blocks...)
		}
		for _, tc := range m.ToolCalls {
			blocks = append(blocks, ir.Block{Type: ir.BlockToolUse, ToolUse: toolUseFromCall(tc)})
		}
		if len(m.ToolCalls) == 0 && m.FunctionCall != nil {
			// 废弃形态但载荷在手：name+arguments 直接进 IR。不读则旧兼容
			// 上游的函数调用整段蒸发。tool_calls 同在时以 tool_calls 为准，
			// 两槽位不重复进 IR。name 为空不丢整条——与流式 announcePending
			// 同款补 unknown_tool 占位，否则历史里「决定调用工具却没给名字」
			// 的调用会在此静默蒸发，模型看不到自己调用过。
			name := m.FunctionCall.Name
			if name == "" {
				name = unknownToolName
			}
			// 废弃形态没有原生 id：解码期合成配对 id（响应侧 DecodeResponse
			// 对 legacy function_call 早已同款合成）。带空 id 出站时
			// chat/anthropic/responses 上游必填调用 id，整条请求 400；
			// 空 id 也不进配对索引，随后的结果消息会被当孤儿降级。
			// seq 全请求递增：前后两轮的同一函数名因此拿到不同 id，
			// 不会撞成「重复 tool_use」把结果配错轮次。
			legacy.seq++
			id := codec.SynthToolID("chat-legacy-in", name, legacy.seq)
			legacy.pending = append(legacy.pending, legacyFunctionCall{name: name, id: id})
			blocks = append(blocks, ir.Block{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{
				ID:    id,
				Name:  name,
				Input: m.FunctionCall.Arguments,
			}})
		}
		msg := ir.Message{Role: ir.RoleAssistant, Content: blocks, Name: m.Name}
		// assistant 历史的音频引用（{audio:{id}}）：多轮音频上下文里唯一
		// 允许回传的形态。显式 null 与缺省同义，都不算引用。
		if len(m.Audio) > 0 && string(m.Audio) != "null" {
			var a audioRef
			if json.Unmarshal(m.Audio, &a) == nil {
				msg.AudioID = a.ID
			}
		}
		out.Messages = append(out.Messages, msg)
		return nil

	case roleUser, "":
		blocks, err := decodeContent(m.Content)
		if err != nil {
			return err
		}
		out.Messages = append(out.Messages, ir.Message{Role: ir.RoleUser, Content: blocks, Name: m.Name})
		return nil

	default:
		return fmt.Errorf("unknown role %q", m.Role)
	}
}

func onlyToolResults(blocks []ir.Block) bool {
	for _, b := range blocks {
		if b.Type != ir.BlockToolResult {
			return false
		}
	}
	return len(blocks) > 0
}

// toolUseFromCall 把 wire 工具调用转成 IR。type=custom 是本族原生形态
// （官方 ChatCompletionMessageCustomToolCall）：此前只读 function 槽位，
// custom 调用被伪造成空名函数调用，客户端按函数名路由必然落空。custom 的
// 自由文本入参进 InputText，Input 同时放一份 {"input":…} 投影——外族协议
// 只有 JSON 参数槽位，投影让跨族编码无需知道 Kind 就能降级出合法形状。
func toolUseFromCall(tc wireToolCall) *ir.ToolUse {
	var t *ir.ToolUse
	if tc.Type == "custom" && tc.Custom != nil {
		t = &ir.ToolUse{
			ID:        tc.ID,
			Name:      tc.Custom.Name,
			Kind:      ir.ToolCustom,
			InputText: tc.Custom.Input,
		}
		t.Input = string(ir.MarshalCustomInput(t.InputText))
	} else {
		t = &ir.ToolUse{
			ID:    tc.ID,
			Name:  tc.Function.Name,
			Input: tc.Function.Arguments,
		}
	}
	// Gemini thoughtSignature 经 OpenAI 兼容载体回放：提取到 IR 签名槽并剥净 id 后缀。
	sig, cleanID := extractToolThoughtSignature(tc)
	t.ID = cleanID
	if sig != "" {
		t.Signature = sig
		t.SignatureFrom = codec.ProtocolGemini
	}
	return t
}

// decodeContent 认字符串、parts 数组与 null 三种形态。
func decodeContent(raw json.RawMessage) ([]ir.Block, error) {
	return decodeContentParts(raw, false)
}

// decodeAssistantContent 解码助手消息 content：官方助手 content 联合里另有
// type=refusal 部件（ChatCompletionContentPartRefusalParam），须解回 BlockRefusal
// 而非当成未知 part 落 BlockOpaque（跨族会被当不透明块报错或丢掉拒绝语义）。
func decodeAssistantContent(raw json.RawMessage) ([]ir.Block, error) {
	return decodeContentParts(raw, true)
}

func decodeContentParts(raw json.RawMessage, allowRefusal bool) ([]ir.Block, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		if text == "" {
			return nil, nil
		}
		return []ir.Block{{Type: ir.BlockText, Text: text}}, nil
	}

	// 逐 part 拆原文而非一次性 []wirePart：未知 part 型要整块留成不透明块供
	// 同族回吐，且单个 part 的形状冲突不该拖垮同消息的其他 part。
	var raws []json.RawMessage
	if err := json.Unmarshal(raw, &raws); err != nil {
		return nil, fmt.Errorf("content must be a string or a parts array: %w", err)
	}
	out := make([]ir.Block, 0, len(raws))
	for _, r := range raws {
		block, err := decodePartMode(r, allowRefusal)
		if err != nil {
			return nil, err
		}
		out = append(out, block)
	}
	return out, nil
}

// decodePart 解单个 content part 的原文。未知 part 型整块留成不透明块（同族逐字
// 回吐、跨族由编码器报错）；part 内字段形状冲突时同样归不透明块；连判别值都读
// 不出来才算真畸形，报错。
func decodePart(raw json.RawMessage) (ir.Block, error) {
	return decodePartMode(raw, false)
}

func decodePartMode(raw json.RawMessage, allowRefusal bool) (ir.Block, error) {
	var p wirePart
	if err := json.Unmarshal(raw, &p); err != nil {
		if wt := partTypeOf(raw); wt != "" {
			return ir.Block{Type: ir.BlockOpaque,
				Opaque: &ir.Opaque{WireType: wt, Body: raw, From: Name}}, nil
		}
		return ir.Block{}, fmt.Errorf("content part is not valid: %w", err)
	}
	pcb := ""
	if len(p.PromptCacheBreakpoint) > 0 && string(p.PromptCacheBreakpoint) != "null" {
		pcb = string(p.PromptCacheBreakpoint)
	}
	switch p.Type {
	case partText, "":
		return ir.Block{Type: ir.BlockText, Text: p.Text, PromptCacheBreakpoint: pcb}, nil
	case partRefusal:
		if allowRefusal {
			return ir.Block{Type: ir.BlockRefusal, Text: p.Refusal}, nil
		}
		return ir.Block{Type: ir.BlockOpaque,
			Opaque: &ir.Opaque{WireType: p.Type, Body: raw, From: Name}}, nil
	case partImageURL:
		if p.ImageURL == nil {
			return ir.Block{}, fmt.Errorf("image_url part needs a url")
		}
		media := decodeImageURL(p.ImageURL.URL)
		media.Detail = p.ImageURL.Detail
		return ir.Block{Type: ir.BlockImage, Media: media, PromptCacheBreakpoint: pcb}, nil
	case partInputAudio:
		if p.InputAudio == nil {
			return ir.Block{}, fmt.Errorf("input_audio part needs a payload")
		}
		return ir.Block{Type: ir.BlockAudio, Media: &ir.Media{
			MediaType: audioMediaType(p.InputAudio.Format),
			Data:      normalizeInlineBase64(p.InputAudio.Data),
		}, PromptCacheBreakpoint: pcb}, nil
	case partFile:
		if p.File == nil {
			return ir.Block{}, fmt.Errorf("file part needs a payload")
		}
		media := &ir.Media{Name: p.File.Filename}
		if p.File.FileData != "" {
			if t, data, ok := splitDataURI(p.File.FileData); ok {
				media.MediaType, media.Data = t, data
			} else if u := strings.TrimSpace(p.File.FileData); !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
				// OpenAPI 将 file_data 定义为 base64 encoded file data；客户端常省略 data: 头。
				// 先按裸 base64 试解，成功则进 Data 槽（MediaType 留空交由 Name 后缀/魔数嗅探）。
				if raw, ok := decodeBareBase64(u); ok {
					media.Data = base64.StdEncoding.EncodeToString(raw)
				} else {
					media.URL = p.File.FileData
				}
			} else {
				media.URL = p.File.FileData
			}
		} else {
			// file_id 指向上游已存的文件，本服务不解引用：
			// 原样进 FileID，同族编码时带回；当 URL 透传会让别族
			// 上游拿一个 id 去当链接抓。
			media.FileID = p.File.FileID
		}
		return ir.Block{Type: codec.FilePartBlockKind(media), Media: media, PromptCacheBreakpoint: pcb}, nil
	default:
		// 未知 part 型原样留成不透明块，不降级成文本也不报错：降级会把别家载荷
		// 拼进正文，而 OpenAI 两系的客户端确实会发来本仓没建模的 part 型。同族
		// （chat）逐字回吐无损，跨族由编码器报错（见 encodeContent 的 BlockOpaque）。
		return ir.Block{Type: ir.BlockOpaque,
			Opaque: &ir.Opaque{WireType: p.Type, Body: raw, From: Name}}, nil
	}
}

// partTypeOf 只从 part 原文里抠出判别值 type，供形状冲突时给不透明块定型。
func partTypeOf(raw json.RawMessage) string {
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return ""
	}
	return head.Type
}

// audioMediaType 把本协议的裸格式名补成完整 media type。
// 未知格式仍加 audio/ 前缀：具体子类型不认得，但「这是音频」这个事实要保住。
func audioMediaType(format string) string {
	switch format {
	case "":
		return ""
	case "wav":
		return "audio/wav"
	case "mp3":
		return "audio/mpeg"
	case "opus":
		// OpenAI 兼容生态的 opus 音频实为 Ogg/Opus 容器，映射到 Gemini 白名单内的 audio/ogg。
		return "audio/ogg"
	case "x-aac":
		return "audio/aac"
	default:
		return "audio/" + format
	}
}

// decodeImageURL 拆 data URI。本协议用单个 url 字段同时表达内联 base64
// 与远程链接，而 IR 分开存，因为 Anthropic 与 Gemini 都要求分开给出。
func decodeImageURL(url string) *ir.Media {
	media, data, ok := splitDataURI(url)
	if !ok {
		return &ir.Media{URL: url}
	}
	return &ir.Media{MediaType: media, Data: data}
}

func decodeBareBase64(s string) ([]byte, bool) {
	compact := strings.Map(func(r rune) rune {
		if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			return -1
		}
		return r
	}, s)
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if raw, err := enc.DecodeString(compact); err == nil && len(raw) > 0 {
			return raw, true
		}
	}
	return nil, false
}

func splitDataURI(url string) (media, data string, ok bool) {
	rest, found := strings.CutPrefix(url, "data:")
	if !found {
		return "", "", false
	}
	head, payload, found := strings.Cut(rest, ",")
	if !found {
		return "", "", false
	}
	media, ok = dataURIMediaType(head)
	if !ok {
		return "", "", false
	}
	return media, normalizeInlineBase64(payload), true
}

// normalizeInlineBase64 把 data URI / input_audio 携带的 base64 归一成标准编码。
// IR 的 Media.Data 约定为标准 base64；MIME 折行空白或 URL-safe 字母表原样带进
// Gemini inlineData.data / Anthropic source.data 会触发上游 400 或 SDK 校验失败。
// 解不出来时保留原串（非 base64 内容交由编码侧既有降级路径处理），不静默清空媒体。
func normalizeInlineBase64(s string) string {
	if s == "" {
		return s
	}
	if raw, ok := decodeBareBase64(s); ok {
		return base64.StdEncoding.EncodeToString(raw)
	}
	return s
}

// dataURIMediaType 从 data URI 的头部取出 media type，并确认载荷是 base64。
//
// 参数列表可以有任意多项（RFC 2397 的 charset 之外实测还有别的），base64 恒在末位。
// 只切第一个分号的话，合法的 image/png;charset=utf-8;base64 会拿到
// "charset=utf-8;base64" 去比 "base64"，比不上，于是整段内联图片被当成远程 URL
// 塞进 Media.URL——上游去拉一个几百 KB 的伪链接，或者被降级成文本。
//
// 中间那些参数描述的是文本编码，对 base64 载荷无意义，丢掉不损失什么，所以不报有损。
func dataURIMediaType(head string) (string, bool) {
	i := strings.LastIndex(head, ";")
	// i < 0 覆盖 data:base64,xxx 这种形态：那个 base64 占的是 media type 位，
	// 载荷并不是 base64，认下来会让出站编出一份上游解不开的载荷。
	if i < 0 || !strings.EqualFold(head[i+1:], "base64") {
		return "", false
	}
	// media type 可能为空（data:;base64,...），交给 SniffMediaType 去猜。
	if j := strings.Index(head, ";"); j >= 0 {
		return head[:j], true
	}
	return head, true
}

func decodeStop(raw json.RawMessage) ([]string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var one string
	if err := json.Unmarshal(raw, &one); err == nil {
		if one == "" {
			return nil, nil
		}
		return []string{one}, nil
	}
	var many []string
	if err := json.Unmarshal(raw, &many); err != nil {
		return nil, fmt.Errorf("must be a string or a string array: %w", err)
	}
	return many, nil
}

func decodeToolChoice(raw json.RawMessage, notes *[]string) (*ir.ToolChoice, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var mode string
	if err := json.Unmarshal(raw, &mode); err == nil {
		switch mode {
		case "auto":
			return &ir.ToolChoice{Mode: ir.ToolChoiceAuto}, nil
		case "required":
			return &ir.ToolChoice{Mode: ir.ToolChoiceAny}, nil
		case "none":
			return &ir.ToolChoice{Mode: ir.ToolChoiceNone}, nil
		default:
			return nil, fmt.Errorf("unknown mode %q", mode)
		}
	}
	// 对象形态是一个 typed 联合（官方 ChatCompletionToolChoiceOptionParam）：
	// function / custom / allowed_tools 三种变体字段互不相同，必须靠 type 分派，
	// 不能只认 function.name 有无硬猜——那会把合法的 custom（名字在嵌套
	// custom.name）与 allowed_tools（没有 function 槽）当畸形 400 掉，客户端
	// 既拿不到限制也拿不到注记。姊妹 responses 解码器早已收下这两个形态。
	var typed struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &typed); err != nil {
		return nil, fmt.Errorf("must be a string or a function object: %w", err)
	}
	switch typed.Type {
	case "allowed_tools":
		// 白名单形态（官方 ChatCompletionAllowedToolChoiceParam）：type 说的是
		// 「这是一条选择策略」而不是某个已声明工具的类型，内层 allowed_tools.mode
		// 才说要不要必须调，allowed_tools.tools 是被允许的工具定义（名字在
		// 逐条的 function.name）。解成 Mode + AllowedTools：出站没有这一维的
		// 槽位，靠 codec.ShapeRequest 的 enforceToolAllowlist 把声明的工具收窄
		// 成白名单交集等价实现（见 ir.ToolChoice.AllowedTools / AllowlistNarrow）。
		var obj struct {
			AllowedTools *struct {
				Mode  string            `json:"mode"`
				Tools []json.RawMessage `json:"tools"`
			} `json:"allowed_tools"`
		}
		if err := json.Unmarshal(raw, &obj); err != nil {
			return nil, fmt.Errorf("allowed_tools must be an object: %w", err)
		}
		// 官方 ChatCompletionAllowedToolChoiceParam.allowed_tools、
		// ChatCompletionAllowedToolsParam.mode / .tools 均为 Required。
		// 缺内层对象、缺 mode 或空 mode、tools 缺席/null/空数组时若静默落到
		// Mode=Auto 且 AllowedTools 为空，AllowlistApplies()=false 会让
		// 「只允许这零个工具」退化成「允许全部已声明工具」，方向完全反了。
		// Responses 的缺省宽容形态由 responses/allowedtools_test.go 锁定，
		// 这里只收紧 Chat 的必填信封校验；tools 里全是 MCP 等非函数选择子
		// 时不在此拒，但落 none 禁调并留注记（见下方零函数名回退）。
		if obj.AllowedTools == nil {
			return nil, fmt.Errorf("allowed_tools.allowed_tools object is required")
		}
		if obj.AllowedTools.Mode == "" {
			return nil, fmt.Errorf("allowed_tools.mode is required and must be \"auto\" or \"required\"")
		}
		if m := obj.AllowedTools.Mode; m != "auto" && m != "required" {
			return nil, fmt.Errorf("allowed_tools.mode must be \"auto\" or \"required\", got %q", m)
		}
		if len(obj.AllowedTools.Tools) == 0 {
			return nil, fmt.Errorf("allowed_tools.tools must be a non-empty array of tool selectors")
		}
		out := &ir.ToolChoice{Mode: ir.ToolChoiceAuto}
		if obj.AllowedTools.Mode == "required" {
			out.Mode = ir.ToolChoiceAny
		}
		var dropped int
		out.AllowedTools, dropped = decodeAllowedToolNames(obj.AllowedTools.Tools)
		if dropped > 0 && notes != nil {
			*notes = append(*notes, fmt.Sprintf(
				"dropped %d non-function selector(s) in allowed_tools: only function names can narrow the function allowlist, server_label was not treated as a function name",
				dropped))
		}
		if len(out.AllowedTools) == 0 && len(obj.AllowedTools.Tools) > 0 {
			// 白名单非空但没有任何可映射为函数名的条目（全是 MCP 等非函数选择子）：
			// 若留成 auto/required 且 AllowedTools 为空，AllowlistApplies 为假会跳过
			// 收窄，出站把全量函数工具连同 auto/required 发给上游，把「只允许这些
			// 非函数工具」反转成「可以/必须调被排除的函数工具」。与姊妹 responses
			// 解码器同款处理：落 none 禁调，参照 R6-R4 零匹配落 none。
			out.Mode = ir.ToolChoiceNone
			if notes != nil {
				*notes = append(*notes, "allowed_tools contained only non-function selectors; fell back to tool_choice none so excluded function tools are not called")
			}
		}
		return out, nil
	case "custom":
		// 指名自定义工具（官方 ChatCompletionNamedToolChoiceCustomParam）：名字
		// 在嵌套 custom.name，不在 function.name。此前被 "function.name is
		// required" 400 拒掉——客户端的合法请求根本进不来。结构化字段（Mode/
		// Name）照常供整形与跨族使用；原文进 Raw 并标 RawFamily=本族，只有 chat
		// 出站会逐字回写（custom 指名换成 function 会让上游在函数表里找不到这个
		// 自定义工具）。外族按具名工具编码，见 ir.ToolChoice.RawFamily。
		var obj struct {
			Custom struct {
				Name string `json:"name"`
			} `json:"custom"`
		}
		if err := json.Unmarshal(raw, &obj); err != nil {
			return nil, fmt.Errorf("custom must be an object: %w", err)
		}
		if obj.Custom.Name == "" {
			return nil, fmt.Errorf("custom.name is required")
		}
		return &ir.ToolChoice{
			Mode:      ir.ToolChoiceTool,
			Name:      obj.Custom.Name,
			Raw:       append(json.RawMessage(nil), raw...),
			RawFamily: Name,
		}, nil
	}
	var obj wireToolChoiceObject
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, fmt.Errorf("must be a string or a function object: %w", err)
	}
	// R6-R8：官方 ChatCompletionNamedToolChoiceParam 的 type 必填且只准是
	// "function"（扁平 {"type":"bogus","function":{"name":"f"}} 不得蒙混过关）；
	// type 留空只给废弃扁平 {"name":...} 形态放行。
	if obj.Type != "" && obj.Type != "function" {
		return nil, fmt.Errorf("unsupported tool_choice type %q: expected \"function\"", obj.Type)
	}
	if obj.Function.Name == "" {
		// 废弃 function_call 的指名形态是扁平 {"name":"x"}（无 type、无
		// function 包装）：同值集折进现代槽位时从这一支命中。带 type 而非
		// function/custom/allowed_tools 的（如写坏的现代键）仍按畸形拒绝。
		var flat struct {
			Type string `json:"type"`
			Name string `json:"name"`
		}
		if json.Unmarshal(raw, &flat) == nil && flat.Type == "" && flat.Name != "" {
			return &ir.ToolChoice{Mode: ir.ToolChoiceTool, Name: flat.Name}, nil
		}
		return nil, fmt.Errorf("function.name is required")
	}
	return &ir.ToolChoice{Mode: ir.ToolChoiceTool, Name: obj.Function.Name}, nil
}

// decodeAllowedToolNames 取 allowed_tools.tools 里的工具名。本协议的条目形如
// {"type":"function","function":{"name":…}}；chat 风格的裸 {"name":…} 与裸
// 字符串也照收——白名单本质是一串名字。认不出来就当没有：宁可少收窄（无从
// 收窄时整形阶段会报出）也不要凭空捏一个名字进去。与 responses 的同名解码器
// 同口径（两族的白名单条目形态一致）。
func decodeAllowedToolNames(list []json.RawMessage) ([]string, int) {
	var names []string
	dropped := 0
	for _, item := range list {
		var s string
		if err := json.Unmarshal(item, &s); err == nil {
			if s != "" {
				names = append(names, s)
			} else {
				dropped++
			}
			continue
		}
		var obj struct {
			Type     string `json:"type"`
			Name     string `json:"name"`
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		}
		if err := json.Unmarshal(item, &obj); err != nil {
			dropped++
			continue
		}
		if obj.Type != "" && obj.Type != "function" {
			// MCP 等带 name 的非函数选择子指向的是服务端工具，不是同名函数工具
			// （与姊妹 responses 解码器同口径，r296 锁定）：混进函数白名单会把
			// 被排除的同名函数收窄成唯一可调用工具并强制调用，方向完全反了。
			dropped++
			continue
		}
		name := obj.Name
		if name == "" {
			name = obj.Function.Name
		}
		if name != "" {
			names = append(names, name)
		} else {
			dropped++
		}
	}
	return names, dropped
}

func badRequest(msg string) error {
	return ir.NewError(ir.ErrInvalidRequest, 400, "invalid_request_error", msg)
}

// decodeResponseFormat 把本协议的 response_format 解成 IR 形态。
//
// type 为 text 解成 nil：那是默认形态，不是一项要求。解成一个非 nil 值会让
// 出站把「没要求结构化」写成「要求纯文本」，在不支持该字段的协议上还会
// 多报一条假的有损诊断。
func decodeResponseFormat(w *wireResponseFormat) (*ir.ResponseFormat, error) {
	if w == nil {
		return nil, nil
	}
	switch w.Type {
	case "", "text":
		// 默认形态，不是一项要求。
		return nil, nil
	case "json_object":
		return &ir.ResponseFormat{Kind: ir.ResponseFormatJSON}, nil
	case "json_schema":
		out := &ir.ResponseFormat{Kind: ir.ResponseFormatSchema}
		if w.JSONSchema != nil {
			out.Name = w.JSONSchema.Name
			out.Description = w.JSONSchema.Description
			out.Schema = string(w.JSONSchema.Schema)
			out.Strict = w.JSONSchema.Strict
		}
		return out, nil
	default:
		// 未知类型不能静默解成 nil：那等于把「要求某种结构化输出」悄悄降级成
		// 「不要求」，客户端拿到自由文本还以为约束生效。与 tool_choice 同口径 400。
		return nil, fmt.Errorf("unknown response_format type %q", w.Type)
	}
}
