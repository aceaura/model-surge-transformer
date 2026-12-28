package gemini

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/codec/schemadialect"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// EncodeRequest 把 IR 编成 generateContent 请求体。
//
// 没有 model 与 stream 字段：前者在 URL 路径里，后者由方法名决定，
// 都由 Endpoint 处理。
func EncodeRequest(req *ir.Request) ([]byte, error) {
	body, _, err := encodeRequestWithOrphans(req)
	return body, err
}

func encodeRequestWithOrphans(req *ir.Request) ([]byte, []string, error) {
	if req == nil {
		return nil, nil, fmt.Errorf("gemini: nil request")
	}
	// 工具结果靠函数名回指，所以先建一张 id→FIFO 函数名队列。
	// 必须整份请求扫一遍才建得全：结果块与产生它的调用块在不同消息里。
	names := newToolNameCursor(req)
	keepToolID := codec.GeminiSupportsFunctionCallID(req.Model)

	w := wireRequest{}
	if len(req.Labels) > 0 {
		w.Labels = make(map[string]string, len(req.Labels))
		for k, v := range req.Labels {
			w.Labels[k] = v
		}
	}
	if tier, ok := codec.MapGeminiServiceTierRequest(req.ServiceTier); ok {
		w.ServiceTier = tier
	}
	if len(req.System) > 0 {
		w.SystemInstruction = &wireContent{Parts: []wirePart{{Text: joinText(req.System)}}}
	}

	// 本协议不要求 contents 首条是 user：model 起头的会话上游照收，
	// 故不像 anthropic 出站那样补占位首条消息。
	for i, m := range req.Messages {
		contents, err := encodeMessage(m, names, keepToolID)
		if err != nil {
			return nil, nil, fmt.Errorf("gemini: messages[%d]: %w", i, err)
		}
		w.Contents = append(w.Contents, contents...)
	}
	if len(w.Contents) == 0 {
		// 消息全被空壳/空文本过滤掉时补最小 user 回合（与 ensureNonEmptyMessages
		// 共用同一占位字面量），否则 Gemini 拒收缺失或空 contents。
		w.Contents = []wireContent{{Role: roleFor(ir.RoleUser), Parts: []wirePart{{Text: codec.ConversationPlaceholder}}}}
	}

	if len(req.Tools) > 0 {
		decls := make([]wireFunctionDecl, 0, len(req.Tools))
		for _, t := range req.Tools {
			decl := wireFunctionDecl{Name: t.Name, Description: t.Description}
			if t.Schema != "" {
				if codec.GeminiToolParametersMisfit(req.Model, t.Schema) {
					decl.ParametersJSONSchema = json.RawMessage(t.Schema)
				} else {
					decl.Parameters = json.RawMessage(t.Schema)
				}
			}
			if t.ResponseSchema != "" {
				decl.Response = json.RawMessage(t.ResponseSchema)
			} else if t.ResponseJSONSchema != "" {
				decl.ResponseJSONSchema = json.RawMessage(t.ResponseJSONSchema)
			}
			decls = append(decls, decl)
		}
		// 全部声明放进一个 tools 元素：分散成多个元素上游也认，
		// 但单元素是官方示例的形态，兼容性更稳。
		w.Tools = []wireTools{{FunctionDeclarations: decls}}
	}
	w.ToolConfig = encodeToolConfig(req.ToolChoice, w.Tools)

	cfg := &wireGenerateCfg{
		Temperature:   req.Temperature,
		TopP:          req.TopP,
		TopK:          req.TopK,
		StopSequences: req.StopSequences,
	}
	if req.MaxTokens > 0 {
		n := req.MaxTokens
		cfg.MaxOutputTokens = &n
	}
	switch {
	case req.Thinking.Off():
		// thinkingBudget 显式为 0 是默认的关闭表达；同时不要 includeThoughts，
		// 关了推理还要求返回思考内容是自相矛盾的请求。
		// 两条模型线例外（Bifrost setThinkingBudgetZeroIfSupported，有损注记由
		// codec.shapeGeminiThinkingOffModelGate 按同一谓词给出）：
		// Gemini 3+ 无关闭开关且零预算破坏工具选择，改发最低 thinkingLevel；
		// Gemini 2.5 Pro 拒零预算（400），省略 thinkingConfig 走模型默认预算。
		switch {
		case codec.GeminiThinkingOffNeedsLowestLevel(req.Model):
			cfg.ThinkingConfig = &wireThinkinCfg{ThinkingLevel: codec.GeminiLowestThinkingLevel(req.Model)}
		case codec.GeminiThinkingOffOmitsConfig(req.Model):
			// 省略 thinkingConfig
		default:
			zero := 0
			cfg.ThinkingConfig = &wireThinkinCfg{ThinkingBudget: &zero}
		}
	case req.Thinking.On():
		tc := &wireThinkinCfg{IncludeThoughts: true}
		// Gemini 3+ 原生用 thinkingLevel 离散档位（R4 规则 13 / OpenRouter）：
		// 客户端给了可映射档位且无显式数值预算时直传 thinkingLevel，不塞 thinkingBudget。
		// 判据与 DescribeLossy 共用 codec.GeminiNativeThinkingLevel，保证诊断不报假合成。
		if level := codec.GeminiNativeThinkingLevel(req.Model, req.Thinking); level != "" {
			tc.ThinkingLevel = level
			cfg.ThinkingConfig = tc
			break
		}
		// Gemini 4 移除了 thinkingBudget（写则 400，Bifrost applyThinkingBudget）：
		// 显式正预算折算并夹紧成 thinkingLevel；动态预算 -1 或未映射 effort 不写预算与档位，
		// 由模型自主决定思考量（includeThoughts 仍为 true）。
		if !codec.GeminiSupportsThinkingBudget(req.Model) {
			tc.ThinkingLevel = codec.GeminiBudgetOnlyThinkingLevel(req.Model, req.Thinking)
			cfg.ThinkingConfig = tc
			break
		}
		budget := req.Thinking.BudgetTokens
		// Gemini 2.5 用 token 数表达思考强度：只有 effort 没有预算时折成预算。
		// budget == 0 而非 <= 0：负数（如 -1）是 Gemini 原生的「模型自动决定
		// 思考量」预算，必须原样保留，不能被 effort 折算覆盖掉。
		if budget == 0 {
			budget = budgetForEffort(req.Thinking.Effort, req.MaxTokens)
		}
		// Gemini 2.5 各子型号对正预算有独立上下限（如 Pro 128..32768、Flash 上限 24576），
		// 越界直发上游 400；动态预算 -1 与非 2.5 模型由谓词原样放行。
		budget = codec.ClampGemini25ThinkingBudget(req.Model, budget)
		tc.ThinkingBudget = &budget
		cfg.ThinkingConfig = tc
	}
	if !codec.GeminiRejectsPenaltyParams(req.Model) {
		cfg.CandidateCount = req.Candidates
	}
	// Gemini logprobs 计数上限为 20，且只在 responseLogprobs=true 时生效；
	// 解析与诊断注记共用 codec.ResolveGeminiLogProbs（Bifrost 同款映射）。
	lp := codec.ResolveGeminiLogProbs(req.LogProbs, req.TopLogProbs)
	cfg.ResponseLogprobs = lp.ResponseLogprobs
	cfg.Logprobs = lp.Logprobs
	// Gemini seed 线宽是 int32：OpenAI 等来源的 64 位 seed 超界时夹紧而非发去 400。
	cfg.Seed, _, _ = codec.ResolveGeminiSeed(req.Seed)
	if !codec.GeminiRejectsPresenceFrequencyPenalty(req.Model) {
		cfg.PresencePenalty = req.PresencePenalty
		cfg.FrequencyPenalty = req.FrequencyPenalty
	}
	// R7-C1：Gemini 3.x 之前的模型会拒收「JSON responseMimeType/responseSchema +
	// 函数声明」的组合。优先保住 function calling，不写 JSON 响应约束（有损说明由
	// DescribeLossy 按同一 GeminiJSONToolsConflict 谓词给出）。
	if !codec.GeminiJSONToolsConflict(req) {
		applyResponseFormat(cfg, req.ResponseFormat, req.Model)
	}
	w.GenerationConfig = cfg

	body, err := json.Marshal(w)
	if err != nil {
		return nil, nil, err
	}
	notes := make([]string, 0, len(names.orphanIDs))
	for _, id := range names.orphanIDs {
		notes = append(notes, fmt.Sprintf("orphan tool_result %q demoted to text", id))
	}
	return body, notes, nil
}

// budgetForEffort 把 effort 档位折成 token 预算。
// 无 max_tokens 参照时用固定档位；有 max_tokens 时不超过其一半——
// Gemini 的思考 token 与正文共享 maxOutputTokens 额度，若把全部额度
// 划给思考（旧实现 high/max 直接返回 maxTokens），模型一旦用满预算，
// 正文就会拿到 0 token 的空回答。
func budgetForEffort(effort string, maxTokens int) int {
	budget := 8192
	switch effort {
	case "low", "minimal":
		budget = 2048
	case "high", "max", "xhigh":
		budget = 24576
	}
	if maxTokens > 0 && budget > maxTokens/2 {
		budget = maxTokens / 2
	}
	if budget < 1 {
		budget = 1
	}
	return budget
}

// outboundToolID 决定写进请求体的调用 id：本服务合成的一律省略。
//
// 本协议的 id 是可选字段，缺席时上游按调用顺序消歧；而合成的 id 上游
// 从未见过，发回去它有权拒绝或错配。
//
// 只在写 wire 时省略，不在 IR 上清空：toolNames 那张 id→name 表以 id 为键，
// IR 里的 id 一清，tool_result 就填不出 name，整个请求会因为对不上调用被拒。
func outboundToolID(id string, keepToolID bool) string {
	if !keepToolID || codec.IsSynthToolID(id) {
		return ""
	}
	return id
}

// toolNameCursor 维护 id→函数名 FIFO 队列（R9-07）。
//
// 本协议的 functionResponse 只有 name 没有 id（或 id 在旧代被省略），而 IR 的
// tool_result 只记 id。单值 map 会在同 id 多次出现时后写覆盖前写，导致后一份
// 结果顶掉前一份的名字；FIFO 游标按出现顺序消费，未消费完的剩余同名调用
// 也不会串到别的结果上。空函数名不入表，查不到时返回空串由调用方降级为文本。
type toolNameCursor struct {
	byID      map[string][]string
	pos       map[string]int
	orphanIDs []string
}

func newToolNameCursor(req *ir.Request) *toolNameCursor {
	c := &toolNameCursor{byID: map[string][]string{}, pos: map[string]int{}}
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.Type == ir.BlockToolUse && b.ToolUse != nil && b.ToolUse.ID != "" && codec.CrossFamilyToolUseName(b.ToolUse) != "" {
				c.byID[b.ToolUse.ID] = append(c.byID[b.ToolUse.ID], codec.CrossFamilyToolUseName(b.ToolUse))
			}
		}
	}
	return c
}

func (c *toolNameCursor) next(id string) string {
	q := c.byID[id]
	i := c.pos[id]
	if i >= len(q) {
		return ""
	}
	c.pos[id] = i + 1
	return q[i]
}

// encodeMessage 把一条 IR 消息编成一到多个 content。
//
// 是一对多：工具结果在本协议里必须是 user 角色的独立 content，
// 而 IR 把它和别的块放在同一条消息里。
func encodeMessage(m ir.Message, names *toolNameCursor, keepToolID bool) ([]wireContent, error) {
	var (
		out           []wireContent
		parts         []wirePart
		responseParts []wirePart
	)
	for _, b := range m.Content {
		switch b.Type {
		case ir.BlockText, ir.BlockRefusal:
			// 本协议没有 refusal part：拒绝正文并入文本而不是丢弃，
			// 「这是拒绝」由 finishReason=SAFETY 承载。丢正文会让历史里
			// 这一轮变成空回复，模型看不到自己拒绝过。
			// 空文本 part 不承载信息且触发 Gemini 非空 text 校验（Vercel
			// convert-to-google-messages.ts 同样跳过 text=="" 的 part）；
			// 整则消息全空时下方 len(parts)>0 门控会把该条一并略过。
			if b.Text == "" {
				continue
			}
			parts = append(parts, wirePart{Text: b.Text})
		case ir.BlockImage, ir.BlockAudio, ir.BlockDocument, ir.BlockFile:
			if b.Media == nil {
				return nil, fmt.Errorf("%s block without payload", b.Type)
			}
			// 三载体全空（如 Responses 客户端只给 file_id 的 input_file）：本协议
			// 没有「引用上游文件服务」这一维，照编下去是 data:"" 的空 inlineData，
			// 上游拒收整轮。降级为文本让模型知道这里本有个文件，与下面 MIME 不在
			// 白名单时的处置一致；损耗由有损诊断报出。
			if !b.Media.HasPayload() {
				parts = append(parts, wirePart{Text: codec.DowngradeMedia(b).Text})
				continue
			}
			media := codec.SniffMediaType(b.Media)
			// Gemini 开发者 API 对已上传的 /files/ 资源在服务端记录原始 MIME，
			// fileData.mimeType 非必填（google-genai FileData.mime_type is_required=False）。
			// 无扩展名、嗅不出 MIME 的 Files API fileData 不能降级成文本占位，
			// 原样回写 fileUri 并省略 mimeType（与 Bifrost 同形）。
			if media == "" && geminiFilesURINoMIME(b.Media) {
				part := wirePart{FileData: &wireFileData{
					FileURI: b.Media.URL, DisplayName: b.Media.Name}}
				attachGeminiPartMediaMeta(&part, b.Media)
				parts = append(parts, part)
				continue
			}
			// 本协议对 mimeType 有白名单且它是必填项：类型不在白名单里
			// 或压根嗅不出，发出去都会被上游拒收，只能降级为文本。
			if !supportedMIME(media) {
				parts = append(parts, wirePart{Text: codec.DowngradeMedia(b).Text})
				continue
			}
			if b.Media.URL != "" && codec.GeminiFileURIFetchable(b.Media.URL) {
				part := wirePart{FileData: &wireFileData{
					MimeType: media, FileURI: b.Media.URL, DisplayName: b.Media.Name}}
				attachGeminiPartMediaMeta(&part, b.Media)
				parts = append(parts, part)
				continue
			}
			// URL 的 scheme 不在 fileData 可拉取集（ftp:// / file:// 等）：
			// 有内联字节时回落 inlineData（下方），不让必败的引用压过在手字节；
			// URL-only 则降级为携带原引用的文本占位，损耗由有损诊断报出。
			if b.Media.URL != "" && b.Media.Data == "" {
				parts = append(parts, wirePart{Text: codec.DowngradeMedia(b).Text})
				continue
			}
			part := wirePart{InlineData: &wireBlob{
				MimeType: media, Data: b.Media.Data, DisplayName: b.Media.Name}}
			attachGeminiPartMediaMeta(&part, b.Media)
			parts = append(parts, part)
		case ir.BlockThinking:
			if b.Thinking == nil {
				continue
			}
			// 推理是带 thought 标记的 text part，不是独立的 part 类型。
			part := wirePart{Text: b.Thinking.Text, Thought: true}
			// 签名只在同族协议间有效，别家的发过来会被拒。判定与有损诊断共用一处出处。
			if !codec.ForeignSignature(b.Thinking, Name) {
				part.ThoughtSignature = b.Thinking.Signature
			}
			// 空壳判据与 anthropic 编码器同口径（anthropic/encode_request.go:416）：
			// 正文为空且没有可写回的同族签名才整块跳过。空正文但签名可写回**不是**
			// 空壳——签名本身就是 gemini 扩展思考续话的载荷，gemini 自己的解码器
			// （decode_stream.go:727-734，case p.Thought 不带 text!="" 门控）就会从
			// 无正文的 thought part 产出这种形状；多轮历史回放时丢掉它等于丢掉续话
			// 凭据。此前这里只判 Text=="" 就 continue，把同族签名一并静默丢弃（违
			// 规则 a），且与保全同形状的 anthropic/responses 不对称（违规则 c）。诊断
			// 侧空壳注记按 name==anthropic 门控（lossy.go:457）、同族签名本就不报
			// （sigDropReason 判 no-drop），故保全后不会双报；异族签名仍被上面门控
			// 成空、在此跳过，其丢弃由 lossy.go:468 的 thinking signature 注记报出。
			if part.Text == "" && part.ThoughtSignature == "" {
				continue
			}
			// 仅签名思考块（Text=="" 且同族签名可写回）若紧跟在纯文本或媒体
			// （inlineData/fileData）part 之后，回填为该 part 自身的 thoughtSignature：
			// 入站解码对「非思考 text part / 媒体 part 带 thoughtSignature」产出的正是
			// [BlockText|BlockMedia, 仅签名 BlockThinking]，这样同族往返逐形还原，
			// 不把签名挪成独立的 thought:true part。functionResponse part 上的签名
			// （入站产出 [BlockToolResult, 仅签名 BlockThinking]）同理并回 functionResponse
			// part 自身——它落在 responseParts 队列，故 parts 并接失败时再试 responseParts。
			if part.Text == "" && part.ThoughtSignature != "" &&
				(mergeSigIntoPrevPart(&parts, part.ThoughtSignature) ||
					mergeSigIntoPrevPart(&responseParts, part.ThoughtSignature)) {
				continue
			}
			parts = append(parts, part)
		case ir.BlockToolUse:
			if b.ToolUse == nil {
				return nil, fmt.Errorf("tool_use block without payload")
			}
			// args 是 RawMessage 对象槽位：残缺/非对象参数直接放进去会
			// 让整个请求体 marshal 失败或违反对象约束，静默换成 {} 则让
			// 工具不带参数执行（真实副作用）。原文挪进 ir.RawArgsKey 保真。
			// ObjectInput：custom 形态的自由文本以 {"input":…} 投影落进对象槽。
			args, _ := ir.NormalizeToolInput([]byte(b.ToolUse.ObjectInput()))
			// 回指靠 name，但 id 是本协议的可选字段：上游原生的 id 带上，
			// 能让它原样穿过一轮，省掉下一轮解码时的合成。
			part := wirePart{FunctionCall: &wireFunctionCall{
				Name: codec.CrossFamilyToolUseName(b.ToolUse),
				Args: args,
				ID:   outboundToolID(b.ToolUse.ID, keepToolID),
			}}
			// 签名写回 part 自身：本协议就是这样表达工具调用的推理凭据。
			// 异族的不写（DescribeLossy 已经为它留了说明）——把别家的密文
			// 发过来会让上游拒整轮。判据必须与有损诊断（toolSigDropReason）、
			// 以及上面思考块那条（ForeignSignature）同源：既看来源族，也看密文
			// 前缀。只看 SignatureFrom==Name 会漏掉「来源被标成 gemini、密文却
			// 是别家前缀（gAAAA… 归 responses）」的历史/伪造数据——诊断报「已
			// 剥离」而编码器照发，既自相矛盾又把会被上游拒整轮的密文送出去。
			if _, drop := codec.ForeignToolSignature(b.ToolUse.Signature, b.ToolUse.SignatureFrom, Name, true); !drop {
				part.ThoughtSignature = b.ToolUse.Signature
			}
			parts = append(parts, part)
		case ir.BlockToolResult:
			if b.ToolResult == nil {
				return nil, fmt.Errorf("tool_result block without payload")
			}
			name := names.next(b.ToolResult.ToolUseID)
			if name == "" {
				// 查不到真实函数名时严禁拿 ToolUseID 充当函数名（外部 ID 如
				// call_xxx/toolu_xxx 不是已声明函数名，上游必 400）；与
				// ir.Sanitize 的孤儿降级同口径转成文本块保留事实（R9-07）。
				names.orphanIDs = append(names.orphanIDs, b.ToolResult.ToolUseID)
				parts = append(parts, wirePart{Text: fmt.Sprintf(
					"[tool result for %s]: %s", b.ToolResult.ToolUseID, joinText(b.ToolResult.Content))})
				continue
			}
			payload, err := wrapResponse(b.ToolResult)
			if err != nil {
				return nil, err
			}
			responseParts = append(responseParts, wirePart{FunctionResponse: &wireFunctionResp{
				Name: name, Response: payload, ID: outboundToolID(b.ToolResult.ToolUseID, keepToolID),
			}})
		case ir.BlockServerToolUse, ir.BlockWebSearchToolResult:
			// 服务端托管工具块没有本族 part 形态：整块跳过。落进 default
			// 会硬报错，伪装成 functionCall 则是伪造一场客户端从未发起、
			// 也永远等不到结果的调用。损耗由 DescribeLossy 统一报出。
			continue
		case ir.BlockContainerUpload:
			// 容器文件引用块没有本族 part 形态：整块跳过。落进 default 会硬报错，
			// 伪装成 inlineData/fileData 则会把只有 file_id 的容器引用当普通附件
			// 投递。损耗由 DescribeLossy 统一报出。
			continue
		case ir.BlockOpaque:
			// 只有产自本族的不透明 part 才能逐字回放（raw 原样进 part 数组）；
			// 别族（anthropic/chat_completions/responses）的不透明块在本族没有
			// 对应 part 型，逐字发过去是上游不认识的结构，降级成文本又会污染
			// 正文，故报错（判据见 codec.OpaqueVerbatimFor，理由见 ir.BlockOpaque）。
			if codec.OpaqueVerbatimFor(b.Opaque, Name) {
				parts = append(parts, wirePart{raw: b.Opaque.Body})
				continue
			}
			o := b.Opaque
			wt, from := "", ""
			if o != nil {
				wt, from = o.WireType, o.From
			}
			return nil, fmt.Errorf(
				"cannot carry opaque block %q produced by protocol %q into %s: the block type is only defined in the protocol that produced it", wt, from, Name)
		default:
			return nil, fmt.Errorf("cannot encode block type %q", b.Type)
		}
	}

	// 工具结果与普通文本同属一个 user 回合时放进同一条 user content：
	// Gemini 原生允许同一 user content 内同时携带 functionResponse 与 text
	//（入站解码亦如此解析），拆成两条连续 role=user 反而制造相邻同角色轮次。
	if len(responseParts) > 0 {
		if roleFor(m.Role) == roleUser {
			out = append(out, wireContent{Role: roleUser, Parts: append(responseParts, parts...)})
			return out, nil
		}
		out = append(out, wireContent{Role: roleUser, Parts: responseParts})
	}
	if len(parts) > 0 {
		out = append(out, wireContent{Role: roleFor(m.Role), Parts: parts})
	}
	return out, nil
}

// mergeSigIntoPrevPart 把仅签名块的签名并回紧邻的上一个可承接签名的 part
// （纯文本 part、inlineData/fileData 媒体 part，或 functionResponse part）。入站
// 解码对「text/媒体/functionResponse part 带 thoughtSignature」产出的正是
// [BlockText|BlockMedia|BlockToolResult, 仅签名 BlockThinking]，并回原 part 才能
// 同族往返逐形还原。已带签名、思考 part、工具调用（functionCall）与不透明 raw
// 一律不并，避免跨块错位挂接。functionResponse 只出现在 responseParts 队列，
// 对 parts 的既有并接行为不变；本扩展仅让 responseParts 侧的并接得以命中。
func mergeSigIntoPrevPart(parts *[]wirePart, sig string) bool {
	if sig == "" || len(*parts) == 0 {
		return false
	}
	last := &(*parts)[len(*parts)-1]
	if last.Thought || last.ThoughtSignature != "" ||
		last.FunctionCall != nil || len(last.raw) > 0 {
		return false
	}
	isText := last.Text != ""
	isMedia := last.InlineData != nil || last.FileData != nil
	isFunctionResponse := last.FunctionResponse != nil
	if !isText && !isMedia && !isFunctionResponse {
		return false
	}
	last.ThoughtSignature = sig
	return true
}

// supportedMIME 查 Caps 声明的白名单。
// 判定只留一处出处：诊断说丢了而编码器实际发出去，比不诊断更糟——
// 排查的人会照着诊断去找一个不存在的原因。
func supportedMIME(media string) bool {
	return outboundCodec{}.Caps().AcceptsMedia(media)
}

// geminiFilesURINoMIME 报告该媒体能否以省略 mimeType 的 Gemini Files API fileData 投递。
func geminiFilesURINoMIME(m *ir.Media) bool {
	return m != nil && m.URL != "" && m.Data == "" &&
		strings.HasPrefix(m.URL, "https://generativelanguage.googleapis.com/") &&
		strings.Contains(m.URL, "/files/") && codec.SniffMediaType(m) == ""
}

// wrapResponse 把工具结果包成 response 要求的对象形态。
// 本协议不接受裸字符串，必须是对象。
func wrapResponse(result *ir.ToolResult) (json.RawMessage, error) {
	text := joinText(result.Content)
	key := "output"
	if result.IsError {
		key = "error"
	}
	return json.Marshal(map[string]string{key: text})
}

// roleFor 把 IR 角色映射成本协议的取值：assistant 在这里叫 model。
func roleFor(role ir.Role) string {
	if role == ir.RoleAssistant {
		return roleModel
	}
	return roleUser
}

func joinText(blocks []ir.Block) string {
	var b strings.Builder
	for _, block := range blocks {
		switch block.Type {
		case ir.BlockText:
			b.WriteString(block.Text)
		case ir.BlockToolResult:
			// 嵌套的工具结果内容也要展开，否则内容会静默丢失。
			if block.ToolResult != nil {
				b.WriteString(joinText(block.ToolResult.Content))
			}
		}
	}
	return b.String()
}

func encodeToolConfig(tc *ir.ToolChoice, tools []wireTools) *wireToolConfig {
	if tc == nil {
		return nil
	}
	cfg := &wireFuncCallCfg{}
	switch tc.Mode {
	case ir.ToolChoiceAuto:
		// Gemini proto 约束：allowedFunctionNames 仅允许出现在 ANY/VALIDATED，
		// AUTO 绝不能写（否则上游 400）；AUTO 白名单靠收窄后的 tools 表达。
		cfg.Mode = modeAuto
	case ir.ToolChoiceAny:
		cfg.Mode = modeAny
		// R6-R7：原生 allowedFunctionNames 槽直写，但只能写最终声明里
		// 仍存活的函数名（AllowedTools 可能含交集外残名，写进原生槽会
		// 触发上游 undeclared function 400）。交集为空则不写原生槽。
		if len(tc.AllowedTools) > 0 {
			declared := map[string]bool{}
			for _, group := range tools {
				for _, d := range group.FunctionDeclarations {
					declared[d.Name] = true
				}
			}
			seen := map[string]bool{}
			for _, name := range tc.AllowedTools {
				if declared[name] && !seen[name] {
					seen[name] = true
					cfg.AllowedFunctionNames = append(cfg.AllowedFunctionNames, name)
				}
			}
		}
	case ir.ToolChoiceNone:
		cfg.Mode = modeNone
	case ir.ToolChoiceTool:
		// 本协议没有「必须用这一个工具」的模式，用 ANY 加白名单表达。
		cfg.Mode = modeAny
		cfg.AllowedFunctionNames = []string{tc.Name}
	default:
		return nil
	}
	return &wireToolConfig{FunctionCallingConfig: cfg}
}

// applyResponseFormat 写出本协议的结构化输出要求。
//
// schema 要过同一套方言归一：responseSchema 与工具 schema 受的是同一个
// OpenAPI 3.0 子集约束（表外关键字会被拒成 400 Invalid JSON payload），
// 原样发 JSON Schema 会让整轮被拒。归一失败时退成「只要求是 JSON」，
// 那仍满足客户端的最低要求，比整轮 400 强。
func applyResponseFormat(cfg *wireGenerateCfg, rf *ir.ResponseFormat, model string) {
	if rf == nil {
		return
	}
	if rf.MIMEType != "" {
		cfg.ResponseMimeType = rf.MIMEType
	} else {
		cfg.ResponseMimeType = "application/json"
	}
	if rf.Kind != ir.ResponseFormatSchema || rf.Schema == "" {
		return
	}
	if codec.GeminiResponseSchemaMisfit(model, rf.Schema) {
		// R7-A1：走原生 responseJsonSchema（标准 JSON Schema 槽位），不写 OpenAPI 版
		// responseSchema，避免 $ref/const 等被剥掉；但对 Google 明确忽略/弱化的
		// allOf/oneOf 做显式归一，注记在 responseSchemaLossNotes 成对复算。
		nr := codec.NormalizeGeminiResponseJSONSchema([]byte(rf.Schema))
		if nr.Changed {
			cfg.ResponseJSONSchema = json.RawMessage(nr.Out)
		} else {
			cfg.ResponseJSONSchema = json.RawMessage(rf.Schema)
		}
		return
	}
	res, err := schemadialect.Normalize([]byte(rf.Schema), outboundCodec{}.Caps().SchemaDialect)
	if err != nil || res.Omit {
		return
	}
	if res.Changed {
		cfg.ResponseSchema = json.RawMessage(res.Out)
		return
	}
	cfg.ResponseSchema = json.RawMessage(rf.Schema)
}

// responseSchemaLossNotes 复算 applyResponseFormat 的降级，把静默丢弃变成有损
// 诊断。判据与 applyResponseFormat 逐条对齐（同样调 Normalize、同样看
// err/Omit/DroppedKeys/Truncated），否则报的与真丢的会漂移。
//
// 与工具 schema 的 shapeToolSchema 对称：那条路径早就报了这三类丢弃，响应
// schema 走的是另一条编码路（EncodeRequest 内，不回传 note），此前完全静默。
// 客户端会直接 JSON.parse 响应，schema 被削掉约束或整个退成纯 JSON 模式，
// 拿到不合 schema 的载荷是它无从归因的硬失败。
func responseSchemaLossNotes(rf *ir.ResponseFormat, model string) []string {
	if rf == nil || rf.Kind != ir.ResponseFormatSchema || rf.Schema == "" {
		return nil
	}
	if codec.GeminiResponseSchemaMisfit(model, rf.Schema) {
		// OpenAPI 轨道的剔除注记不再适用，但 Google 原生轨会忽略 allOf、把 oneOf 当非互斥
		// anyOf、忽略带兄弟 type 的 anyOf——这三类必须成对发出 SeverityLoss 注记。
		nr := codec.NormalizeGeminiResponseJSONSchema([]byte(rf.Schema))
		var notes []string
		if nr.DroppedAllOf {
			notes = append(notes, codec.ResponseSchemaIgnoredConstraintsNote(Name, "allOf: Gemini ignores allOf during schema compilation and does not enforce it during generation"))
		}
		if nr.FoldedOneOf {
			notes = append(notes, "replaced response_format.schema oneOf with anyOf (gemini treats oneOf like anyOf without mutual exclusivity across branches), branches that overlap are not rejected")
		}
		if nr.IgnoredSiblingUnion {
			notes = append(notes, codec.ResponseSchemaIgnoredConstraintsNote(Name, "anyOf with sibling type: Gemini ignores anyOf on any node that also sets a sibling type, so only the sibling type and properties are enforced"))
		}
		return notes
	}
	res, err := schemadialect.Normalize([]byte(rf.Schema), outboundCodec{}.Caps().SchemaDialect)
	if err != nil {
		return []string{codec.ResponseSchemaDowngradeNote(Name, "schema is not valid JSON")}
	}
	if res.Omit {
		return []string{codec.ResponseSchemaDowngradeNote(Name, "schema has no properties to constrain")}
	}
	var notes []string
	if res.Truncated {
		notes = append(notes, codec.ResponseSchemaTruncatedNote(Name))
	}
	if len(res.DroppedKeys) > 0 {
		notes = append(notes, codec.ResponseSchemaDroppedKeysNote(Name, res.DroppedKeys))
	}
	return notes
}

// attachGeminiPartMediaMeta 仅在 media part（inlineData / fileData 非空）上回写
// part 级 videoMetadata / mediaResolution，文本等其它 part 绝不携带（防 Google 400）。
func attachGeminiPartMediaMeta(part *wirePart, m *ir.Media) {
	if m == nil || (part.InlineData == nil && part.FileData == nil) {
		return
	}
	if len(m.VideoMetadata) > 0 {
		var vm wirePartVideoMetadata
		if err := json.Unmarshal([]byte(m.VideoMetadata), &vm); err == nil {
			part.VideoMetadata = &vm
		}
	}
	if len(m.MediaResolution) > 0 {
		var mr wirePartMediaResolution
		if err := json.Unmarshal([]byte(m.MediaResolution), &mr); err == nil {
			part.MediaResolution = &mr
		}
	}
}
