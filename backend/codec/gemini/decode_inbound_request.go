package gemini

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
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
}

// DecodeRequest 把 Gemini generateContent 请求体解成 IR。
func DecodeRequest(body []byte) (*ir.Request, error) {
	var w inboundGenerateReq
	if err := json.Unmarshal(body, &w); err != nil {
		return nil, ir.NewError(ir.ErrInvalidRequest, 400, "INVALID_ARGUMENT",
			fmt.Sprintf("malformed request body: %v", err))
	}

	out := &ir.Request{
		Model:  w.Model,
		Stream: w.Stream,
	}

	if w.SystemInstruction != nil {
		for _, p := range w.SystemInstruction.Parts {
			if p.Text != "" {
				out.System = append(out.System, ir.Block{Type: ir.BlockText, Text: p.Text})
			}
		}
	}

	// functionResponse 原生只带 name 与可选 id：同族客户端不总是回填 id，
	// 所以按函数名维护一个待配对队列，结果到达时优先按显式 id 对齐，
	// 否则按 FIFO 弹出同名最早的未应答调用。
	pendingByName := map[string][]string{}
	seq := 0

	for _, c := range w.Contents {
		role := ir.RoleUser
		if c.Role == roleModel || c.Role == "assistant" {
			role = ir.RoleAssistant
		}
		var blocks []ir.Block
		for _, p := range c.Parts {
			switch {
			case p.FunctionCall != nil:
				id := p.FunctionCall.ID
				if id == "" {
					seq++
					id = codec.SynthToolID("gemini-in", p.FunctionCall.Name, seq)
				}
				pendingByName[p.FunctionCall.Name] = append(pendingByName[p.FunctionCall.Name], id)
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
				fr := p.FunctionResponse
				id := fr.ID
				q := pendingByName[fr.Name]
				if id != "" {
					for i, pending := range q {
						if pending == id {
							pendingByName[fr.Name] = append(q[:i], q[i+1:]...)
							break
						}
					}
				} else if len(q) > 0 {
					id = q[0]
					pendingByName[fr.Name] = q[1:]
				} else {
					// 孤儿结果找不到同名未应答调用：用函数名兜底留痕，
					// 后续 Sanitize 会按孤儿规则降级为文本，不静默蒸发内容。
					id = fr.Name
				}
				text, isErr := functionResponseText(fr.Response)
				blocks = append(blocks, ir.Block{
					Type: ir.BlockToolResult,
					ToolResult: &ir.ToolResult{
						ToolUseID: id,
						Content:   []ir.Block{{Type: ir.BlockText, Text: text}},
						IsError:   isErr,
					},
				})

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
				blocks = append(blocks, ir.Block{Type: codec.MediaKindFor(m.MediaType), Media: m})

			case p.FileData != nil:
				m := &ir.Media{
					MediaType: p.FileData.MimeType,
					URL:       p.FileData.FileURI,
					Name:      p.FileData.DisplayName,
				}
				blocks = append(blocks, ir.Block{Type: codec.MediaKindFor(m.MediaType), Media: m})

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
		if len(blocks) > 0 {
			out.Messages = append(out.Messages, ir.Message{Role: role, Content: blocks})
		}
	}

	if w.ToolConfig == nil && w.ToolConfigSnake != nil {
		w.ToolConfig = w.ToolConfigSnake
	}
	out.Tools = decodeInboundTools(w.Tools, &out.DecodeNotes)
	out.ToolChoice = decodeInboundToolChoice(w.ToolConfig, &out.DecodeNotes)
	decodeInboundGenerationConfig(w.GenerationConfig, out)

	if w.CachedContent != "" {
		out.DecodeNotes = append(out.DecodeNotes, codec.DedupeNotes([]string{
			fmt.Sprintf("dropped cachedContent %q from gemini request: IR carries no explicit cache-resource reference", w.CachedContent),
		})...)
	}
	out.DecodeNotes = codec.DedupeNotes(out.DecodeNotes)
	return out, nil
}

// functionResponseText 从 functionResponse.response 提取文本与错误标志。
// 约定优先：error 键表示失败，output 键（或兼容的 content 键）表示成功正文；
// 两者都不在时把整个 response 对象原样保留，不丢结构。
func functionResponseText(raw json.RawMessage) (string, bool) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return "", false
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err == nil && obj != nil {
		if v, ok := obj["error"]; ok && string(v) != "null" {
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
		if err := json.Unmarshal(raw, &obj); err != nil {
			continue
		}
		var wt wireTools
		if declRaw, ok := obj["functionDeclarations"]; ok {
			if err := json.Unmarshal(declRaw, &wt.FunctionDeclarations); err == nil {
				for _, d := range wt.FunctionDeclarations {
					schema := lowercaseSchemaTypes(d.Parameters)
					if (schema == "" || schema == "null") && len(d.ParametersJSONSchema) > 0 && string(d.ParametersJSONSchema) != "null" {
						// parametersJsonSchema 本就是标准小写 JSON Schema，无需再做 OpenAPI type 大写归一。
						schema = string(d.ParametersJSONSchema)
					}
					if schema == "" || schema == "null" {
						schema = `{"type":"object"}`
					}
					out = append(out, ir.Tool{
						Name: d.Name, Description: d.Description, Schema: schema,
					})
				}
			}
		}
		var skipped []string
		for k := range obj {
			if k != "functionDeclarations" {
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
		switch {
		case tc.ThinkingBudget != nil && *tc.ThinkingBudget == 0:
			out.Thinking = &ir.ThinkingConfig{Enabled: ir.ThinkingOff()}
		case tc.ThinkingLevel != "":
			// Gemini 3 原生 thinkingLevel（兼容 protojson 大写枚举写法如 "HIGH"）：
			// 折成 IR Effort 而非丢失，下游 Anthropic/Chat/Responses 可按各自档位或预算承接。
			out.Thinking = &ir.ThinkingConfig{
				Enabled: ir.ThinkingOn(), Effort: strings.ToLower(strings.TrimSpace(tc.ThinkingLevel)),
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
	} else if g.ResponseMimeType == "application/json" {
		out.ResponseFormat = &ir.ResponseFormat{Kind: ir.ResponseFormatJSON}
	}
}

// lowercaseSchemaTypes 把 Gemini OpenAPI Schema 里大写的类型枚举（OBJECT / STRING 等）
// 归一为 IR 统一的小写 JSON Schema type。Gemini 的 parameters 与 responseSchema
// 在官方 protojson 与 google-genai SDK 里都会把 Type 序列化成大写（如 {"type":"OBJECT"}），
// 原样搬进 IR 会让 anthropic 等小写 type 协议的上游拒收。
func lowercaseSchemaTypes(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return string(raw)
	}
	lowerTypeInValue(v)
	out, err := json.Marshal(v)
	if err != nil {
		return string(raw)
	}
	return string(out)
}

func lowerTypeInValue(v any) {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if k == "type" {
				if s, ok := val.(string); ok {
					x[k] = strings.ToLower(s)
					continue
				}
			}
			lowerTypeInValue(val)
		}
	case []any:
		for _, item := range x {
			lowerTypeInValue(item)
		}
	}
}
