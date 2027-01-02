package gemini

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// inboundGenerateReq 是客户端发给 Gemini :generateContent / :streamGenerateContent
// 的请求体。与上游 wireRequest 的差别在于：客户端可在 body 里带 model（本服务
// 统一入口按 body.model 路由）与 stream 标志（也可由调用方经方法名指定），
// 另可能带显式缓存资源名 cachedContent。
type inboundGenerateReq struct {
	Model             string            `json:"model"`
	Stream            bool              `json:"stream"`
	Contents          []wireContent     `json:"contents"`
	SystemInstruction *wireContent      `json:"systemInstruction,omitempty"`
	Tools             []json.RawMessage `json:"tools,omitempty"`
	ToolConfig        *wireToolConfig   `json:"toolConfig,omitempty"`
	ToolConfigSnake   *wireToolConfig   `json:"tool_config,omitempty"`
	GenerationConfig  *wireGenerateCfg  `json:"generationConfig,omitempty"`
	CachedContent     string            `json:"cachedContent,omitempty"`
	// SafetySettings 只用于报出丢弃注记：IR 没有安全阈值维度，但客户端显式
	// 设置的按类别阻断阈值不能静默落空（与 cachedContent 同纪律）。
	SafetySettings []json.RawMessage `json:"safetySettings,omitempty"`

	// protojson 同时允许 proto 原名（snake_case），与既有 tool_config 同例。
	SystemInstructionSnake *wireContent      `json:"system_instruction,omitempty"`
	GenerationConfigSnake  *wireGenerateCfg  `json:"generation_config,omitempty"`
	CachedContentSnake     string            `json:"cached_content,omitempty"`
	SafetySettingsSnake    []json.RawMessage `json:"safety_settings,omitempty"`
	ServiceTier            string            `json:"serviceTier,omitempty"`
	ServiceTierSnake       string            `json:"service_tier,omitempty"`
	// Labels 与 ServiceTier 同为顶层请求字段（protojson camelCase 与原名同为 labels）。
	Labels map[string]string `json:"labels,omitempty"`
	// ContinuationToken 只用于报出丢弃注记：官方 GenerateContentConfig.continuation_token
	// 经 _GenerateContentConfig_to_mldev 写在请求体顶层 continuationToken（urlsafe-base64
	// 串），客户端或 SDK 默认 automatic_continuation 循环据此要求从上一轮 CONTINUATION
	// 检查点续跑。IR 请求模型无续跑令牌槽位，与 cachedContent 同纪律：收下、不转发、报出。
	// 用 RawMessage 探针槽（非字符串畸形值不引入新拒收路径），camelCase 与 snake 双名都收。
	ContinuationToken      json.RawMessage `json:"continuationToken,omitempty"`
	ContinuationTokenSnake json.RawMessage `json:"continuation_token,omitempty"`
}

// DecodeRequest 把 Gemini generateContent 请求体解成 IR。
func DecodeRequest(body []byte) (*ir.Request, error) {
	var w inboundGenerateReq
	if err := json.Unmarshal(body, &w); err != nil {
		return nil, ir.NewError(ir.ErrInvalidRequest, 400, "INVALID_ARGUMENT",
			fmt.Sprintf("malformed request body: %v", err))
	}

	// protojson 规范允许 camelCase 与 snake_case 两种键名并存，camelCase 优先。
	if w.ToolConfig == nil && w.ToolConfigSnake != nil {
		w.ToolConfig = w.ToolConfigSnake
	}
	if w.SystemInstruction == nil && w.SystemInstructionSnake != nil {
		w.SystemInstruction = w.SystemInstructionSnake
	}
	if w.GenerationConfig == nil && w.GenerationConfigSnake != nil {
		w.GenerationConfig = w.GenerationConfigSnake
	}
	if w.CachedContent == "" && w.CachedContentSnake != "" {
		w.CachedContent = w.CachedContentSnake
	}
	if w.ServiceTier == "" && w.ServiceTierSnake != "" {
		w.ServiceTier = w.ServiceTierSnake
	}
	if len(w.SafetySettings) == 0 && len(w.SafetySettingsSnake) > 0 {
		w.SafetySettings = w.SafetySettingsSnake
	}

	out := &ir.Request{
		Model:       w.Model,
		Stream:      w.Stream,
		ServiceTier: normalizeServiceTier(w.ServiceTier),
	}
	if len(w.Labels) > 0 {
		out.Labels = make(map[string]string, len(w.Labels))
		for k, v := range w.Labels {
			out.Labels[k] = v
		}
	}

	if w.SystemInstruction != nil {
		for _, p := range w.SystemInstruction.Parts {
			if p.Text != "" {
				out.System = append(out.System, ir.Block{Type: ir.BlockText, Text: p.Text})
			}
			// systemInstruction 不止文本：Gemini 官方允许系统指令带多模态 part
			// （inlineData 图片/PDF、fileData 远程引用，langchain-google-genai
			// _convert_to_parts 即按 text + inline_data 组装 system_instruction）。
			// 此前只读 p.Text，媒体 part 整段静默蒸发——客户端放在系统指令里的
			// 参考图在跨族转发（如 Gemini→Anthropic，Anthropic 的 system 原生收图）
			// 时无声丢失，模型看不到本该约束它的视觉上下文。与 contents 的 part
			// 解码同源归一（嗅探/规范化/媒体类别），让 IR.System 带上媒体块，由各
			// 出站协议按自身承载能力原生携带或降级注记，不在入站这一层提前丢。
			switch {
			case p.InlineData != nil:
				m := &ir.Media{
					MediaType: p.InlineData.MimeType,
					Data:      p.InlineData.Data,
					Name:      p.InlineData.DisplayName,
				}
				applyGeminiPartMediaMeta(m, p)
				m.Data, m.MediaType = normalizeGeminiInline(m.Data, m.MediaType)
				out.System = append(out.System, ir.Block{Type: codec.MediaKindFor(m.MediaType), Media: m})
			case p.FileData != nil:
				m := &ir.Media{
					MediaType: p.FileData.MimeType,
					URL:       p.FileData.FileURI,
					Name:      p.FileData.DisplayName,
				}
				applyGeminiPartMediaMeta(m, p)
				m = normalizeGeminiFile(m)
				out.System = append(out.System, ir.Block{Type: codec.MediaKindFor(m.MediaType), Media: m})
			}
		}
	}

	// functionResponse 原生只带 name 与可选 id：同族客户端不总是回填 id，
	// 所以按函数名维护一个待配对队列，结果到达时优先按显式 id 对齐，
	// 否则按 FIFO 弹出同名最早的未应答调用。
	pendingByName := map[string][]string{}
	// pendingOwner 记录全部未应答调用 id → 所属函数名。FunctionResponse 显式携带的
	// id 是匹配主键（Google 官方 FunctionResponse.id 定义），即便 name 写成了另一个
	// 函数名也不能把结果改写到同名桶队首；只有 id 缺失或不是任何未应答 id 时才回退同名 FIFO。
	pendingOwner := map[string]string{}
	removePendingID := func(name, target string) {
		list := pendingByName[name]
		for i, v := range list {
			if v == target {
				pendingByName[name] = append(list[:i:i], list[i+1:]...)
				return
			}
		}
	}
	seq := 0

	for _, c := range w.Contents {
		role := ir.RoleUser
		if c.Role == roleModel || c.Role == "assistant" {
			role = ir.RoleAssistant
		}
		var blocks []ir.Block
		hasFC, hasFR := false, false
		for _, p := range c.Parts {
			switch {
			case p.FunctionCall != nil:
				hasFC = true
				id := p.FunctionCall.ID
				if id == "" {
					seq++
					id = codec.SynthToolID("gemini-in", p.FunctionCall.Name, seq)
				}
				pendingByName[p.FunctionCall.Name] = append(pendingByName[p.FunctionCall.Name], id)
				pendingOwner[id] = p.FunctionCall.Name
				args := strings.TrimSpace(string(p.FunctionCall.Args))
				if args == "" || args == "null" {
					args = "{}"
				}
				use := &ir.ToolUse{ID: id, Name: p.FunctionCall.Name, Input: args}
				if p.ThoughtSignature != "" {
					use.Signature = p.ThoughtSignature
					use.SignatureFrom = Name
				}
				blocks = append(blocks, ir.Block{Type: ir.BlockToolUse, ToolUse: use})

			case p.FunctionResponse != nil:
				hasFR = true
				fr := p.FunctionResponse
				id := fr.ID
				q := pendingByName[fr.Name]
				matched := false
				if id != "" {
					if realName, ok := pendingOwner[id]; ok {
						// 显式 id 命中任意函数名下的未应答调用：全局按 id 对齐并摘除。
						removePendingID(realName, id)
						delete(pendingOwner, id)
						matched = true
					}
				}
				if !matched {
					if len(q) > 0 {
						// id 缺失，或携带了不属于任何未应答调用的外部/陈旧 id：
						// 按官方 name + sequential order 规则回退配对到队首调用，
						// 避免 Sanitize 把有效结果与调用双双抹掉。
						id = q[0]
						pendingByName[fr.Name] = q[1:]
						delete(pendingOwner, id)
					} else if id == "" {
						// 孤儿结果找不到同名未应答调用：用函数名兜底留痕，
						// 后续 Sanitize 会按孤儿规则降级为文本，不静默蒸发内容。
						id = fr.Name
					}
				}
				text, isErr := functionResponseText(fr.Response)
				blocks = append(blocks, ir.Block{
					Type: ir.BlockToolResult,
					ToolResult: &ir.ToolResult{
						ToolUseID: id,
						Content:   functionResponseContent(text, fr.Parts),
						IsError:   isErr,
					},
				})
				if p.ThoughtSignature != "" {
					// functionResponse part 上的 thoughtSignature 与 text/媒体 part
					// 同款处置（r371aa）：用紧随的仅签名思考块承载，同族往返并回
					// functionResponse part 自身，跨族由统一签名门控剥离并报诊断。
					// 此前这一维被整段静默丢弃，续话凭据蒸发且无注记。
					blocks = append(blocks, ir.Block{Type: ir.BlockThinking, Thinking: &ir.Thinking{
						Signature: p.ThoughtSignature, SignatureFrom: Name,
					}})
				}

			case p.Thought:
				blocks = append(blocks, ir.Block{
					Type: ir.BlockThinking,
					Thinking: &ir.Thinking{
						Text: p.Text, Signature: p.ThoughtSignature, SignatureFrom: Name,
					},
				})

			case p.InlineData != nil:
				m := &ir.Media{
					MediaType: p.InlineData.MimeType,
					Data:      p.InlineData.Data,
					Name:      p.InlineData.DisplayName,
				}
				applyGeminiPartMediaMeta(m, p)
				m.Data, m.MediaType = normalizeGeminiInline(m.Data, m.MediaType)
				blocks = append(blocks, ir.Block{Type: codec.MediaKindFor(m.MediaType), Media: m})
				if p.ThoughtSignature != "" {
					// 媒体 part 上的 thoughtSignature（Gemini 3 图像生成会把续话
					// 凭据挂在 inlineData part 上）与非思考 text part 同款处置：
					// 用紧随的仅签名思考块承载，跨族由统一签名门控剥离并报诊断。
					// 此前这一维被整段静默丢弃，多轮图像推理链断裂且无注记。
					blocks = append(blocks, ir.Block{Type: ir.BlockThinking, Thinking: &ir.Thinking{
						Signature: p.ThoughtSignature, SignatureFrom: Name,
					}})
				}

			case p.FileData != nil:
				m := &ir.Media{
					MediaType: p.FileData.MimeType,
					URL:       p.FileData.FileURI,
					Name:      p.FileData.DisplayName,
				}
				applyGeminiPartMediaMeta(m, p)
				m = normalizeGeminiFile(m)
				blocks = append(blocks, ir.Block{Type: codec.MediaKindFor(m.MediaType), Media: m})
				if p.ThoughtSignature != "" {
					// fileData part 上的 thoughtSignature 同款承载（见 inlineData 分支）。
					blocks = append(blocks, ir.Block{Type: ir.BlockThinking, Thinking: &ir.Thinking{
						Signature: p.ThoughtSignature, SignatureFrom: Name,
					}})
				}

			case p.Text != "":
				// 原样保留（含空白 prefill）：不 trim、不剥 NUL——语义对齐
				// 另外三家入站，畸形输入的后续处置交给 Sanitize 统一判定。
				blocks = append(blocks, ir.Block{Type: ir.BlockText, Text: p.Text})
				if p.ThoughtSignature != "" {
					// 非思考 text part 上的 thoughtSignature（Gemini 3 常挂在
					// 文本或收尾 part 上）用紧随的仅签名思考块承载，跨族由
					// 统一签名门控剥离并报诊断，不静默蒸发续话凭据。
					blocks = append(blocks, ir.Block{Type: ir.BlockThinking, Thinking: &ir.Thinking{
						Signature: p.ThoughtSignature, SignatureFrom: Name,
					}})
				}

			case p.ThoughtSignature != "":
				// 上游/客户端把 thoughtSignature 单独放在无 text 的 part 上。
				blocks = append(blocks, ir.Block{Type: ir.BlockThinking, Thinking: &ir.Thinking{
					Signature: p.ThoughtSignature, SignatureFrom: Name,
				}})

			case p.hasUnknownContent():
				blocks = append(blocks, ir.Block{
					Type: ir.BlockOpaque,
					Opaque: &ir.Opaque{
						WireType: p.unknownKeys[0],
						Body:     append([]byte(nil), p.raw...),
						From:     Name,
					},
				})
			}
		}
		// FunctionCall 由模型产出；官方允许 Content.role 留空，纯 functionCall 回合
		// 即便显式写了 role:"user" 也归正为 assistant，避免工具调用落在 user 角色。
		if hasFC && !hasFR {
			role = ir.RoleAssistant
		}
		if len(blocks) > 0 {
			out.Messages = append(out.Messages, ir.Message{Role: role, Content: blocks})
		}
	}

	out.Tools = decodeInboundTools(w.Tools, &out.DecodeNotes)
	out.ToolChoice = decodeInboundToolChoice(w.ToolConfig, &out.DecodeNotes)
	if note := retrievalConfigDropNote(w.ToolConfig); note != "" {
		out.DecodeNotes = append(out.DecodeNotes, note)
	}
	if note := includeServerSideToolInvocationsDropNote(w.ToolConfig); note != "" {
		out.DecodeNotes = append(out.DecodeNotes, note)
	}
	decodeInboundGenerationConfig(w.GenerationConfig, out)

	if w.CachedContent != "" {
		out.DecodeNotes = append(out.DecodeNotes, codec.DedupeNotes([]string{
			fmt.Sprintf("dropped cachedContent %q from gemini request: IR carries no explicit cache-resource reference", w.CachedContent),
		})...)
	}
	if note := requestContinuationTokenDropNote(w.ContinuationToken, w.ContinuationTokenSnake); note != "" {
		out.DecodeNotes = append(out.DecodeNotes, note)
	}
	if note := safetySettingsDropNote(w.SafetySettings); note != "" {
		out.DecodeNotes = append(out.DecodeNotes, note)
	}
	out.DecodeNotes = codec.DedupeNotes(out.DecodeNotes)
	return out, nil
}

// safetySettingsDropNote 把入站 safetySettings 压成一条丢弃注记。
//
// IR 没有安全阈值维度，跨家族转发时这些设置必然落空；但「客户端显式要求
// 放行/收紧某类内容」与「没提要求」是两种意图，静默吞掉会让调用方以为阈值
// 生效了。与 cachedContent 同纪律：收下、不转发、按类别=阈值报出。
// 条目键名用官方 SafetySetting.category（protojson camel/snake 同名）；顶层
// safetySettings/safety_settings 别名 camelCase 优先。类别排序保证同一组设置
// 产生同一措辞（可被 DedupeNotes 去重）。
func safetySettingsDropNote(raw []json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	pairs := make([]string, 0, len(raw))
	for _, item := range raw {
		var s struct {
			Category  string `json:"category"`
			Threshold string `json:"threshold"`
		}
		if err := json.Unmarshal(item, &s); err != nil {
			continue
		}
		if s.Category == "" && s.Threshold == "" {
			continue
		}
		pairs = append(pairs, s.Category+"="+s.Threshold)
	}
	if len(pairs) == 0 {
		return ""
	}
	sort.Strings(pairs)
	return "dropped safetySettings from gemini request: IR carries no safety-threshold dimension (" +
		strings.Join(pairs, ", ") + ")"
}

// requestContinuationTokenDropNote 把入站顶层续跑令牌压成一条丢弃注记。
//
// 官方 GenerateContentConfig.continuation_token（opaque bytes）经
// _GenerateContentConfig_to_mldev 写在请求体顶层 continuationToken（urlsafe-base64
// 串）：客户端手动续跑或 SDK 默认开启的 automatic_continuation 循环
// （prepare_continuation_config 注入令牌）据此要求上游从上一轮 finishReason=
// CONTINUATION 的检查点接着生成。IR 请求模型无续跑令牌槽位，跨族转发必然落空，
// 同族 gemini 出站 wireRequest 也不承载——续跑请求被当成全新生成。与 cachedContent
// 同纪律：收下、不转发、报出。camelCase 优先、snake_case 兜底（与 cachedContent
// 同规：camel 为非空字符串时取 camel，否则回退 snake）。仅非空 JSON 字符串触发；
// 空串/null/缺席/非字符串畸形一律静默（规则 a），RawMessage 探针槽不引入新拒收。
func requestContinuationTokenDropNote(camel, snake json.RawMessage) string {
	if !nonEmptyJSONString(camel) {
		camel = snake
	}
	if !nonEmptyJSONString(camel) {
		return ""
	}
	return codec.RequestContinuationTokenDropNote()
}

// nonEmptyJSONString 报告 raw 是否为非空 JSON 字符串字面量（null/缺席/空串/
// 非字符串畸形均为假）。
func nonEmptyJSONString(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return false
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return false
	}
	return s != ""
}

// functionResponseText 从 functionResponse.response 提取文本与错误标志。
// 约定优先：error 键表示失败，output 键（或兼容的 content 键）表示成功正文；
// error 与 output/content 并存时两者都保留（官方 error 是「详情（如有）」）；
// 两者都不在时把整个 response 对象原样保留，不丢结构。
func functionResponseText(raw json.RawMessage) (string, bool) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return "", false
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err == nil && obj != nil {
		if v, ok := obj["error"]; ok && string(v) != "null" {
			// error 键表示失败。官方语义里 error 是「错误详情（如有）」，可与
			// output/content 并存（部分成功 + 错误旁注，见 google-genai
			// types.FunctionResponse.response 注解）。此前只取 error 值会把并存的
			// output 正文整段静默丢掉——模型看不到工具已产出的部分结果。两者都在
			// 时正文与错误详情都保留：正文在前、错误详情在后，失败标志照置。
			if o, ok := obj["output"]; ok {
				return jsonValueText(o) + "\n" + jsonValueText(v), true
			}
			if o, ok := obj["content"]; ok {
				return jsonValueText(o) + "\n" + jsonValueText(v), true
			}
			return jsonValueText(v), true
		}
		if v, ok := obj["output"]; ok {
			return jsonValueText(v), false
		}
		if v, ok := obj["content"]; ok {
			return jsonValueText(v), false
		}
	}
	return jsonValueText(raw), false
}

// functionResponseContent 把 functionResponse.response 的文本正文与
// functionResponse.parts 的媒体附件合成 IR ToolResult.Content。
//
// Gemini 3 允许工具结果以多模态 FunctionResponsePart（inlineData/fileData）
// 附在 response 对象旁返回（官方 types.FunctionResponse.parts）。此前只取
// response 字符串，附件静默蒸发，模型看不到工具刚抓取的截图或文件。
// 落到 Anthropic 等原生支持 tool_result 媒体的出站会原样投递；落到文本型
// 工具结果出站则由既有 moveToolResultMedia 统一搬去紧随的用户消息并报注记。
func functionResponseContent(text string, parts []wireFunctionResponsePart) []ir.Block {
	var media []ir.Block
	for _, rp := range parts {
		if rp.InlineData != nil && rp.InlineData.Data != "" {
			m := &ir.Media{
				MediaType: rp.InlineData.MimeType,
				Data:      rp.InlineData.Data,
				Name:      rp.InlineData.DisplayName,
			}
			m.Data, m.MediaType = normalizeGeminiInline(m.Data, m.MediaType)
			media = append(media, ir.Block{Type: codec.MediaKindFor(m.MediaType), Media: m})
		}
		if rp.FileData != nil && rp.FileData.FileURI != "" {
			m := &ir.Media{
				MediaType: rp.FileData.MimeType,
				URL:       rp.FileData.FileURI,
				Name:      rp.FileData.DisplayName,
			}
			m = normalizeGeminiFile(m)
			media = append(media, ir.Block{Type: codec.MediaKindFor(m.MediaType), Media: m})
		}
	}
	if text == "" && len(media) > 0 {
		return media
	}
	return append([]ir.Block{{Type: ir.BlockText, Text: text}}, media...)
}

func jsonValueText(raw json.RawMessage) string {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	return string(raw)
}

func decodeInboundTools(rawTools []json.RawMessage, notes *[]string) []ir.Tool {
	var out []ir.Tool
	for _, raw := range rawTools {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
			// 非对象（或 null）工具条目此前被静默跳过，客户端不知道声明没进 IR。
			*notes = append(*notes, "skipped malformed gemini tool declaration: entry is not a JSON object")
			continue
		}
		declRaw, hasDecl := obj["functionDeclarations"]
		if !hasDecl {
			declRaw, hasDecl = obj["function_declarations"]
		}
		if hasDecl {
			// 按原始元素逐个解：单个声明字段类型错误只跳坏元素、保住同组合法工具，
			// 避免整组反序列化失败把合法声明一起吞掉且不出任何说明。
			var rawDecls []json.RawMessage
			if err := json.Unmarshal(declRaw, &rawDecls); err != nil {
				*notes = append(*notes, "skipped malformed gemini functionDeclarations: expected an array of function declarations")
			} else {
				badDecls := 0
				for _, rawDecl := range rawDecls {
					var d wireFunctionDecl
					if err := json.Unmarshal(rawDecl, &d); err != nil {
						badDecls++
						continue
					}
					schema := lowercaseSchemaTypes(d.Parameters)
					if (schema == "" || schema == "null") && len(d.ParametersJSONSchema) > 0 && string(d.ParametersJSONSchema) != "null" {
						// parametersJsonSchema 本就是标准小写 JSON Schema，无需再做 OpenAPI type 大写归一。
						schema = string(d.ParametersJSONSchema)
					}
					if schema == "" || schema == "null" {
						schema = `{"type":"object"}`
					}
					t := ir.Tool{
						Name: d.Name, Description: d.Description, Schema: schema,
					}
					// 返回类型 schema 两轨互斥：response（OpenAPI 轨）优先，
					// 否则收 responseJsonSchema（兼容 google-genai 的蛇形 misfit
					// 键，wireFunctionDecl.UnmarshalJSON 已归一）。
					if len(d.Response) > 0 && string(d.Response) != "null" {
						t.ResponseSchema = string(d.Response)
					} else if len(d.ResponseJSONSchema) > 0 && string(d.ResponseJSONSchema) != "null" {
						t.ResponseJSONSchema = string(d.ResponseJSONSchema)
					}
					out = append(out, t)
				}
				if badDecls > 0 {
					*notes = append(*notes, fmt.Sprintf(
						"skipped %d malformed gemini functionDeclarations entry(s): expected declaration objects with string fields", badDecls))
				}
			}
		}
		var skipped []string
		for k := range obj {
			if k != "functionDeclarations" && k != "function_declarations" {
				skipped = append(skipped, k)
			}
		}
		if len(skipped) > 0 {
			sort.Strings(skipped)
			*notes = append(*notes, fmt.Sprintf(
				"skipped native gemini tool declaration(s) %s: IR carries only function declarations",
				strings.Join(skipped, ", ")))
		}
	}
	return out
}

func decodeInboundToolChoice(tc *wireToolConfig, notes *[]string) *ir.ToolChoice {
	if tc == nil || tc.FunctionCallingConfig == nil {
		return nil
	}
	cfg := tc.FunctionCallingConfig
	allowed := append([]string(nil), cfg.AllowedFunctionNames...)
	switch strings.ToUpper(cfg.Mode) {
	case modeAuto:
		return &ir.ToolChoice{Mode: ir.ToolChoiceAuto, AllowedTools: allowed}
	case modeAny:
		if len(allowed) == 1 {
			return &ir.ToolChoice{Mode: ir.ToolChoiceTool, Name: allowed[0]}
		}
		return &ir.ToolChoice{Mode: ir.ToolChoiceAny, AllowedTools: allowed}
	case modeNone:
		return &ir.ToolChoice{Mode: ir.ToolChoiceNone}
	case "VALIDATED":
		*notes = append(*notes, "folded gemini toolConfig mode VALIDATED to auto: IR has no validated-only tool choice mode")
		return &ir.ToolChoice{Mode: ir.ToolChoiceAuto, AllowedTools: allowed}
	case "":
		if len(allowed) > 0 {
			return &ir.ToolChoice{Mode: ir.ToolChoiceAuto, AllowedTools: allowed}
		}
		return nil
	default:
		*notes = append(*notes, fmt.Sprintf("folded unknown gemini toolConfig mode %q to auto", cfg.Mode))
		return &ir.ToolChoice{Mode: ir.ToolChoiceAuto, AllowedTools: allowed}
	}
}

// retrievalConfigDropNote 把入站 toolConfig.retrievalConfig 压成一条丢弃注记。
//
// IR 没有检索位置/语言偏置维度（官方 google-genai types.RetrievalConfig：
// lat_lng={latitude,longitude} / language_code，供检索类工具按用户位置与语言
// 偏置结果），跨族转发必然落空，同族 gemini 出站也不承载（encodeToolConfig
// 只重建 functionCallingConfig）；但「客户端显式要求按某位置/语言偏置检索」
// 与「没提要求」是两种意图，静默吞掉会让调用方以为偏置生效了。与
// safetySettings/cachedContent/imageConfig 同纪律：收下、不转发、按 键=值
// 报出。子键 latLng/languageCode 各收 camel 与 proto snake 别名（camelCase
// 优先；官方 SDK 线上形态正是外 camel retrievalConfig + 内 snake lat_lng/
// language_code）；latitude/longitude 单词键两名同名。排序固定保证同一组
// 设置产生同一措辞（可被 DedupeNotes 去重）。null/缺席/空壳（无任何点名值）
// 不算丢弃、不报注记，避免朴素存在性判据的假阳性（与 imageConfig 空壳不计数
// 同规）；显式给出的 0 坐标是合法 WGS84 值，照常计入。非空对象只带未点名
// 子键时仍报出存在性并列出键名，绝不静默丢弃。
func retrievalConfigDropNote(tc *wireToolConfig) string {
	if tc == nil {
		return ""
	}
	trimmed := bytes.TrimSpace(tc.RetrievalConfig)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return ""
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &m); err != nil || len(m) == 0 {
		return ""
	}
	pairs := make([]string, 0, 3)
	latLng, ok := m["latLng"]
	if !ok {
		latLng, ok = m["lat_lng"]
	}
	if ok {
		var ll struct {
			Latitude  *float64 `json:"latitude"`
			Longitude *float64 `json:"longitude"`
		}
		if err := json.Unmarshal(latLng, &ll); err == nil {
			if ll.Latitude != nil {
				pairs = append(pairs, "latitude="+strconv.FormatFloat(*ll.Latitude, 'g', -1, 64))
			}
			if ll.Longitude != nil {
				pairs = append(pairs, "longitude="+strconv.FormatFloat(*ll.Longitude, 'g', -1, 64))
			}
		}
	}
	lang, ok := m["languageCode"]
	if !ok {
		lang, ok = m["language_code"]
	}
	if ok {
		var s string
		if err := json.Unmarshal(lang, &s); err == nil && s != "" {
			pairs = append(pairs, "languageCode="+s)
		}
	}
	if len(pairs) == 0 {
		// 空壳（latLng:{} / languageCode:"" / 全 null）不计；只带未点名子键的
		// 非空对象仍报出存在性并列出键名，绝不静默丢弃。
		unknown := make([]string, 0, len(m))
		for k := range m {
			switch k {
			case "latLng", "lat_lng", "languageCode", "language_code":
				continue
			}
			unknown = append(unknown, k)
		}
		if len(unknown) == 0 {
			return ""
		}
		sort.Strings(unknown)
		return "dropped toolConfig.retrievalConfig from gemini request: IR carries no retrieval-location dimension (" +
			strings.Join(unknown, ", ") + ")"
	}
	sort.Strings(pairs)
	return "dropped toolConfig.retrievalConfig from gemini request: IR carries no retrieval-location dimension (" +
		strings.Join(pairs, ", ") + ")"
}

// includeServerSideToolInvocationsDropNote 只在客户端显式把
// toolConfig.includeServerSideToolInvocations 置为 true 时报出丢弃。
//
// 官方 google-genai types.ToolConfig.include_server_side_tool_invocations
// （bool）要求把服务端工具调用（如 Google Search grounding）连同其响应一并
// 回进 Content 供客户端观察；IR 没有这一「服务端工具调用可见性」维度，跨族
// 转发必然落空，同族 gemini 出站也不承载（encodeToolConfig 只重建
// functionCallingConfig）。但「客户端显式要求看见服务端工具调用」与「没提
// 要求」是两种意图，静默吞掉会让调用方以为可见性生效了。与 retrievalConfig
// 同纪律：收下、不转发、报出。
//
// 判据严格增量：原文以 json.RawMessage 透传不解析进类型化结构，故非 bool 的
// 畸形值不引入新的拒收路径；只有字面 JSON true 才触发注记。false/null/缺席
// 都不算丢弃、不报注记（false 是显式「不要可见性」，null/缺席是没提要求），
// 避免朴素存在性判据的假阳性。键名兼容（camel 优先 + proto snake 别名）在
// wireToolConfig.UnmarshalJSON 里做，这里只看归一后的值。
func includeServerSideToolInvocationsDropNote(tc *wireToolConfig) string {
	if tc == nil {
		return ""
	}
	if string(bytes.TrimSpace(tc.IncludeServerSideToolInvocations)) != "true" {
		return ""
	}
	return codec.ServerSideToolInvocationsDropNote()
}

func decodeInboundGenerationConfig(g *wireGenerateCfg, out *ir.Request) {
	if g == nil {
		return
	}
	out.MaxTokens = 0
	if g.MaxOutputTokens != nil {
		out.MaxTokens = *g.MaxOutputTokens
	}
	out.Temperature = g.Temperature
	out.TopP = g.TopP
	out.TopK = g.TopK
	if len(g.StopSequences) > 0 {
		out.StopSequences = append([]string(nil), g.StopSequences...)
	}
	out.Candidates = g.CandidateCount
	out.LogProbs = g.ResponseLogprobs
	out.TopLogProbs = g.Logprobs
	out.Seed = g.Seed
	out.PresencePenalty = g.PresencePenalty
	out.FrequencyPenalty = g.FrequencyPenalty

	tc := g.ThinkingConfig
	if tc != nil {
		// proto 枚举零值 THINKING_LEVEL_UNSPECIFIED（官方 google-genai SDK 传
		// types.ThinkingLevel.THINKING_LEVEL_UNSPECIFIED 时会原样发出）只表示未指定
		// 档位，不是有效档位名；归一为空串让 budget/includeThoughts 分支接手，
		// 避免把小写枚举名当 effort 原样发给 Chat/Responses 被上游 400 拒收。
		level := strings.ToLower(strings.TrimSpace(tc.ThinkingLevel))
		if level == "thinking_level_unspecified" {
			level = ""
		}
		switch {
		case tc.ThinkingBudget != nil && *tc.ThinkingBudget == 0:
			out.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOff()}
		case level != "":
			// Gemini 3 原生 thinkingLevel（兼容 protojson 大写枚举写法如 "HIGH"）：
			// 折成 IR Effort 而非丢失，下游 Anthropic/Chat/Responses 可按各自档位或预算承接。
			out.Thinking = &ir.ThinkingConfig{
				Enabled: ir.ThinkingOn(), Effort: level,
			}
		case tc.ThinkingBudget != nil && *tc.ThinkingBudget > 0:
			out.Thinking = &ir.ThinkingConfig{
				Enabled: ir.ThinkingOn(), BudgetTokens: *tc.ThinkingBudget,
			}
		case tc.ThinkingBudget != nil && *tc.ThinkingBudget < 0:
			// 负预算 = 模型自动决定思考量。
			out.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOn(), BudgetTokens: *tc.ThinkingBudget}
		case tc.IncludeThoughts:
			out.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOn()}
		}
	}

	if len(g.ResponseSchema) > 0 && string(g.ResponseSchema) != "null" {
		out.ResponseFormat = &ir.ResponseFormat{
			Kind: ir.ResponseFormatSchema, Schema: lowercaseSchemaTypes(g.ResponseSchema),
		}
	} else if len(g.ResponseJSONSchema) > 0 && string(g.ResponseJSONSchema) != "null" {
		out.ResponseFormat = &ir.ResponseFormat{
			Kind: ir.ResponseFormatSchema, Schema: string(g.ResponseJSONSchema),
		}
	} else if g.ResponseMimeType == "application/json" || g.ResponseMimeType == "text/x.enum" {
		out.ResponseFormat = &ir.ResponseFormat{Kind: ir.ResponseFormatJSON}
	}
	// text/x.enum 是 Gemini 枚举输出的原生 MIME：记下原值供同族出站回写，
	// 避免出站一律折成 application/json 改变枚举词元形态。
	if out.ResponseFormat != nil && g.ResponseMimeType == "text/x.enum" {
		out.ResponseFormat.MIMEType = g.ResponseMimeType
	}

	// 输出模态与语音音色映射进 IR 既有的 chat 音频输出维度：大写枚举值
	// （TEXT/AUDIO/IMAGE）归一为小写，与 IR Modalities 值集对齐。
	for _, m := range g.ResponseModalities {
		m = strings.ToLower(strings.TrimSpace(m))
		if m != "" {
			out.Modalities = append(out.Modalities, m)
		}
	}
	if sc := g.SpeechConfig; sc != nil {
		vc := sc.VoiceConfig
		if vc == nil {
			vc = sc.VoiceConfigSnake
		}
		if vc != nil {
			pv := vc.PrebuiltVoiceConfig
			if pv == nil {
				pv = vc.PrebuiltVoiceConfigSnake
			}
			if pv != nil {
				voice := pv.VoiceName
				if voice == "" {
					voice = pv.VoiceNameSnake
				}
				if voice != "" {
					out.AudioOut = &ir.AudioOut{Voice: voice}
				}
			}
			ms := vc.MultiSpeakerVoiceConfig
			if len(ms) == 0 {
				ms = vc.MultiSpeakerVoiceConfigSnake
			}
			if len(ms) > 0 && string(ms) != "null" {
				out.DecodeNotes = append(out.DecodeNotes,
					"dropped gemini multiSpeakerVoiceConfig: IR audio output carries at most one voice")
			}
		}
	}
	// 较新的 generationConfig 级生成旋钮 audioTimestamp / enableAffectiveDialog /
	// mediaResolution（官方 google-genai GenerationConfig 证实存在）：IR 无对应
	// 维度，跨族转发必然落空，同族也不承载。与 safetySettings / cachedContent /
	// multiSpeakerVoiceConfig 同纪律：收下、不转发、报出，避免客户端显式开启的
	// 音频时间戳 / 情感对话 / 媒体分辨率档被静默吞掉。
	if note := geminiNewGenerationKnobsDropNote(g); note != "" {
		out.DecodeNotes = append(out.DecodeNotes, note)
	}
	if note := imageConfigDropNote(g.ImageConfig); note != "" {
		out.DecodeNotes = append(out.DecodeNotes, note)
	}
}

// imageConfigDropNote 把入站 generationConfig.imageConfig 压成一条丢弃注记。
//
// IR 没有图像生成维度（aspectRatio/imageSize/personGeneration 等调参在 chat/
// responses/anthropic 乃至 gemini 出站都无槽位），跨族转发必然落空；但「客户端
// 显式要求某宽高比/尺寸/人物生成策略」与「没提要求」是两种意图，静默吞掉会让
// 调用方以为图像调参生效了。与 safetySettings/cachedContent 同纪律：收下、不
// 转发、按 键=值 报出。子键 aspectRatio/imageSize/personGeneration 各收 camel 与
// proto snake 别名（camelCase 优先）；键排序保证同一组调参产生同一措辞（可被
// DedupeNotes 去重）。null/缺席/空壳对象（无任何子键）不算丢弃、不报注记，避免
// 朴素存在性判据的假阳性（与 logprobsResult 空壳不计数同规）。
func imageConfigDropNote(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return ""
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &m); err != nil || len(m) == 0 {
		return ""
	}
	pairs := make([]string, 0, 3)
	for _, f := range []struct{ camel, snake string }{
		{"aspectRatio", "aspect_ratio"},
		{"imageSize", "image_size"},
		{"personGeneration", "person_generation"},
	} {
		v, ok := m[f.camel]
		if !ok {
			v, ok = m[f.snake]
		}
		if !ok {
			continue
		}
		var s string
		if err := json.Unmarshal(v, &s); err != nil || s == "" {
			continue
		}
		pairs = append(pairs, f.camel+"="+s)
	}
	if len(pairs) == 0 {
		// 非空对象但只带未点名的子键（如 vertex 专属 outputMimeType 等）：
		// 仍报出存在性并列出键名，绝不静默丢弃。
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		return "dropped imageConfig from gemini request: IR carries no image-generation dimension (" +
			strings.Join(keys, ", ") + ")"
	}
	sort.Strings(pairs)
	return "dropped imageConfig from gemini request: IR carries no image-generation dimension (" +
		strings.Join(pairs, ", ") + ")"
}

// geminiNewGenerationKnobsDropNote 把入站 generationConfig 里较新的三个生成旋钮
// 压成一条丢弃注记（键名=值，便于定位）。三者都只在客户端显式给了时才计入：
// bool 指针非 nil、mediaResolution 非空。值为官方枚举/布尔，非敏感串，照实回显。
// 排序固定（audioTimestamp → enableAffectiveDialog → mediaResolution）保证同一组
// 设置产生同一措辞，可被 DedupeNotes 去重、恰好报出一次。
func geminiNewGenerationKnobsDropNote(g *wireGenerateCfg) string {
	var pairs []string
	if g.AudioTimestamp != nil {
		pairs = append(pairs, fmt.Sprintf("audioTimestamp=%t", *g.AudioTimestamp))
	}
	if g.EnableAffectiveDialog != nil {
		pairs = append(pairs, fmt.Sprintf("enableAffectiveDialog=%t", *g.EnableAffectiveDialog))
	}
	if g.MediaResolution != "" {
		pairs = append(pairs, "mediaResolution="+g.MediaResolution)
	}
	if len(pairs) == 0 {
		return ""
	}
	return "dropped gemini generationConfig " + strings.Join(pairs, ", ") +
		": IR carries no audio-timestamp, affective-dialog or generation-level media-resolution dimension, these gemini-specific settings do not reach the upstream"
}

// lowercaseSchemaTypes 把 Gemini OpenAPI Schema（工具 parameters 与 responseSchema）
// 归一为 IR 标准 JSON Schema 形态：type 枚举小写（OBJECT→object）、nullable:true 折进
// type 的 "null" 分支、example 收敛为 examples、剔除 Gemini 专有 propertyOrdering、
// 字符串数值边界还原成数字。
//
// 只在 schema 位置下钻：default/const/enum/example/examples 的值是用户数据，里面
// 恰好出现的 "type":"OBJECT" 等键值对绝不能被当成类型枚举小写化（R7-C4）。
func lowercaseSchemaTypes(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var v any
	// UseNumber 保住 enum/const/default/minimum/maximum 里 64 位整数的原始十进制
	// 字面量：float64 会把 9007199254740993 (2^53+1) 静默舍入成 9007199254740992、
	// 9223372036854775807 (2^63-1) 舍入成 9223372036854776000，工具参数的合法取值
	// 集合就被悄悄改坏（与 schemadialect.Normalize 的 F-06a 精度保护同规）。
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return string(raw)
	}
	// 与 json.Unmarshal 一致：拒绝尾随的第二份 JSON 或垃圾字节。
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return string(raw)
	}
	m, ok := v.(map[string]any)
	if !ok {
		return string(raw)
	}
	lowerGeminiSchemaNode(m)
	out, err := json.Marshal(m)
	if err != nil {
		return string(raw)
	}
	return string(out)
}

// schemaDataValueKeys 的值是字面值数据而非子 schema。
var schemaDataValueKeys = map[string]bool{
	"const": true, "default": true, "enum": true, "example": true, "examples": true,
}

// schemaSingleChildKeys 的值本身是子 schema（或 items 的元组数组）。
var schemaSingleChildKeys = map[string]bool{
	"items": true, "additionalProperties": true, "additionalItems": true,
	"not": true, "if": true, "then": true, "else": true, "contains": true,
	"propertyNames": true, "unevaluatedProperties": true, "unevaluatedItems": true,
}

// schemaMapChildKeys 的值是「属性名/正则 -> 子 schema」映射。
var schemaMapChildKeys = map[string]bool{
	"properties": true, "patternProperties": true,
	// JSON Schema 定义表也是「键 -> 子 schema」映射（Gemini Schema.defs 线上键
	// 即 "defs"，$defs/definitions 来自参数原样携带的标准 JSON Schema 子树）；
	// 不列入会让定义体内的 OBJECT/nullable/propertyOrdering 原样漏出外发。
	"$defs": true, "defs": true, "definitions": true,
}

// schemaArrayChildKeys 的值是子 schema 数组。
var schemaArrayChildKeys = map[string]bool{
	"oneOf": true, "anyOf": true, "allOf": true, "prefixItems": true,
}

// schemaNumericBoundKeys 在 protojson / NumberValue 下可能是字符串数字。
var schemaNumericBoundKeys = map[string]bool{
	"minimum": true, "maximum": true, "exclusiveMinimum": true, "exclusiveMaximum": true,
}

func lowerGeminiSchemaNode(m map[string]any) {
	// 1) type 值小写（字符串或 type 联合数组的元素）。
	switch t := m["type"].(type) {
	case string:
		m["type"] = strings.ToLower(t)
	case []any:
		for i, el := range t {
			if s, ok := el.(string); ok {
				t[i] = strings.ToLower(s)
			}
		}
	}

	// 2) nullable:true 折进 type 的 "null" 分支并删除 nullable 键，与 IR 标准 JSON
	// Schema 口径一致；出站 Gemini 时 dialect.CollapseUnionType 会再还原成
	// type + nullable:true，同族往返无损。
	if nv, exists := m["nullable"]; exists {
		delete(m, "nullable")
		if nb, ok := nv.(bool); ok && nb {
			switch t := m["type"].(type) {
			case string:
				if strings.ToLower(t) != "null" {
					m["type"] = []any{t, "null"}
				}
			case []any:
				hasNull := false
				for _, el := range t {
					if s, ok := el.(string); ok && strings.EqualFold(s, "null") {
						hasNull = true
						break
					}
				}
				if !hasNull {
					m["type"] = append(t, "null")
				}
			default:
				if arr, ok := m["anyOf"].([]any); ok {
					m["anyOf"] = append(arr, map[string]any{"type": "null"})
				} else {
					// $ref / properties / items 等未写显式 type 的节点：nullable:true
					// 不能随删除键一起静默丢失。把当前全部约束收进首个分支，
					// 追加 {"type":"null"} 分支组成标准 JSON Schema anyOf；后续步骤 6
					// 会沿 anyOf 递归完成子 schema 小写化与关键字归一。出站 Gemini
					// dialect 会把「单非空分支 + null 分支」还原为原字段 + nullable:true。
					branch := make(map[string]any, len(m))
					for k, v := range m {
						if k != "anyOf" {
							branch[k] = v
						}
					}
					for k := range m {
						delete(m, k)
					}
					m["anyOf"] = []any{branch, map[string]any{"type": "null"}}
				}
			}
		}
	}

	// 3) example（OpenAPI 单值）收敛为 JSON Schema examples 数组。
	if ex, ok := m["example"]; ok {
		delete(m, "example")
		if _, has := m["examples"]; !has {
			m["examples"] = []any{ex}
		}
	}

	// 4) propertyOrdering 是 Gemini 专有提示；map 序列化已丢字段顺序，跨族外发只会
	// 成为非法关键字，入站即丢弃。
	delete(m, "propertyOrdering")

	// 5) 字符串数字边界还原为数值（仅接受严格 JSON number 字面量）。
	for k := range schemaNumericBoundKeys {
		s, ok := m[k].(string)
		if !ok {
			continue
		}
		s = strings.TrimSpace(s)
		if s == "" || !(s[0] >= '0' && s[0] <= '9' || s[0] == '-') || !json.Valid([]byte(s)) {
			continue
		}
		m[k] = json.Number(s)
	}

	// 6) 只沿已知 schema 子位置递归，不下钻数据值与未知关键字。
	for k, val := range m {
		if schemaDataValueKeys[k] {
			continue
		}
		if schemaSingleChildKeys[k] {
			switch sub := val.(type) {
			case map[string]any:
				lowerGeminiSchemaNode(sub)
			case []any:
				for _, el := range sub {
					if em, ok := el.(map[string]any); ok {
						lowerGeminiSchemaNode(em)
					}
				}
			}
			continue
		}
		if schemaMapChildKeys[k] {
			if sub, ok := val.(map[string]any); ok {
				for _, pv := range sub {
					if pm, ok := pv.(map[string]any); ok {
						lowerGeminiSchemaNode(pm)
					}
				}
			}
			continue
		}
		if schemaArrayChildKeys[k] {
			if arr, ok := val.([]any); ok {
				for _, el := range arr {
					if em, ok := el.(map[string]any); ok {
						lowerGeminiSchemaNode(em)
					}
				}
			}
		}
	}
}

// normalizeGeminiInline 剥掉 data 里误带的 base64 data URI 头（头 mime 在 mimeType 为空时补上），
// 并把折行/无填充 base64 规范成标准 StdEncoding 字符串；非 base64 原文不动。
func normalizeGeminiInline(data, mediaType string) (string, string) {
	if dt, payload, ok := splitGeminiDataURI(data); ok {
		if mediaType == "" {
			mediaType = dt
		}
		data = payload
	}
	if enc := canonicalB64(data); enc != "" {
		return enc, mediaType
	}
	return data, mediaType
}

func normalizeGeminiFile(m *ir.Media) *ir.Media {
	if dt, payload, ok := splitGeminiDataURI(m.URL); ok {
		if m.MediaType == "" {
			m.MediaType = dt
		}
		if enc := canonicalB64(payload); enc != "" {
			m.Data = enc
			m.URL = ""
		}
	}
	return m
}

func canonicalB64(s string) string {
	compact := strings.Map(func(r rune) rune {
		if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			return -1
		}
		return r
	}, s)
	for _, e := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if raw, err := e.DecodeString(compact); err == nil {
			return base64.StdEncoding.EncodeToString(raw)
		}
	}
	return ""
}

func splitGeminiDataURI(s string) (mime, payload string, ok bool) {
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
		return "", "", false
	}
	mt := head
	if j := strings.Index(head, ";"); j >= 0 {
		mt = head[:j]
	}
	return mt, payload, true
}

// applyGeminiPartMediaMeta 把与 inlineData/fileData 同 part 的附属元数据规范化成
// camelCase JSON 存进 IR.Media（只作用媒体块，与 Bifrost applyGeminiPart* 同口径）。
func applyGeminiPartMediaMeta(m *ir.Media, p wirePart) {
	if p.VideoMetadata != nil {
		if raw, err := json.Marshal(p.VideoMetadata); err == nil {
			m.VideoMetadata = string(raw)
		}
	}
	if p.MediaResolution != nil {
		if raw, err := json.Marshal(p.MediaResolution); err == nil {
			m.MediaResolution = string(raw)
		}
	}
}
