package chatcompletions

import "encoding/json"

// wireRequest 是 /chat/completions 的请求体。
type wireRequest struct {
	Model    string        `json:"model"`
	Messages []wireMessage `json:"messages"`
	// MaxTokens 与 MaxCompletionTokens 是同一语义的新旧写法，两个都要认。
	MaxTokens           *int     `json:"max_tokens,omitempty"`
	MaxCompletionTokens *int     `json:"max_completion_tokens,omitempty"`
	Temperature         *float64 `json:"temperature,omitempty"`
	TopP                *float64 `json:"top_p,omitempty"`
	// Stop 可以是字符串或字符串数组。
	Stop          json.RawMessage    `json:"stop,omitempty"`
	Stream        bool               `json:"stream,omitempty"`
	StreamOptions *wireStreamOptions `json:"stream_options,omitempty"`
	Tools         []wireTool         `json:"tools,omitempty"`
	// ToolChoice 可以是字符串枚举或指定函数的对象。
	ToolChoice      json.RawMessage `json:"tool_choice,omitempty"`
	ReasoningEffort string          `json:"reasoning_effort,omitempty"`
	// Functions / FunctionCall 官方废弃多年的请求级形态（Deprecated in
	// favor of tools/tool_choice）。老客户端还在用：解码折进现代槽位
	//（声明与指名不丢），编码不产出废弃键。
	Functions    []json.RawMessage `json:"functions,omitempty"`
	FunctionCall json.RawMessage   `json:"function_call,omitempty"`
	User         string            `json:"user,omitempty"`
	// Metadata 客户端自定义键值（官方至多 16 对，随响应回显）。解码进
	// ir.Request.ClientMetadata，同族回写原样发。
	Metadata map[string]string `json:"metadata,omitempty"`

	// 调参字段。全部用指针以区分「客户端没给」与「给了零值」：
	// penalty 的 0 是不惩罚、seed 的 0 是一个具体种子、logprobs 的 false
	// 是明确不要，三者都与没提不同。
	PresencePenalty  *float64           `json:"presence_penalty,omitempty"`
	FrequencyPenalty *float64           `json:"frequency_penalty,omitempty"`
	Seed             *int               `json:"seed,omitempty"`
	N                *int               `json:"n,omitempty"`
	LogProbs         *bool              `json:"logprobs,omitempty"`
	TopLogProbs      *int               `json:"top_logprobs,omitempty"`
	LogitBias        map[string]float64 `json:"logit_bias,omitempty"`
	ServiceTier      string             `json:"service_tier,omitempty"`
	// PromptCacheKey 提示缓存路由键。值是客户端自选串，日志与诊断不回显。
	PromptCacheKey    string `json:"prompt_cache_key,omitempty"`
	ParallelToolCalls *bool  `json:"parallel_tool_calls,omitempty"`
	// Verbosity 输出啰嗦程度档位（low/medium/high），本协议是顶层字段
	//（responses 挪进了 text 下）。
	Verbosity string `json:"verbosity,omitempty"`
	// SafetyIdentifier 滥用检测标识，user 字段的官方替代。与 user 同一
	// 维度，IR 里独立成槽。值是用户标识，日志与诊断不回显。
	SafetyIdentifier string `json:"safety_identifier,omitempty"`
	// Moderation 请求级审核策略 {model, policy{input/output}}。结构属于
	// 上游产品语义，代理不解析，原文透传。
	Moderation json.RawMessage `json:"moderation,omitempty"`
	// PromptCacheOptions 显式缓存断点控制 {mode, ttl, ...}。同样原文透传。
	PromptCacheOptions json.RawMessage `json:"prompt_cache_options,omitempty"`
	// PromptCacheRetention 缓存最大留存策略 in_memory|24h（与 prompt_cache_options
	// 独立，关乎 ZDR 合规）。string 标量，JSON null 自动归零。
	PromptCacheRetention string              `json:"prompt_cache_retention,omitempty"`
	ResponseFormat       *wireResponseFormat `json:"response_format,omitempty"`

	// Modalities 输出模态（"text"/"audio"），chat 一族专属。
	Modalities []string `json:"modalities,omitempty"`
	// Audio 音频输出配置（仅 modalities 含 "audio" 时有效）。voice 官方
	// 两形态（内置名 string / 自定义 {id} 对象），RawMessage 延迟归一。
	Audio *wireAudioOut `json:"audio,omitempty"`
	// Prediction 预测输出配置 {type:"content",content}，原文透传。
	Prediction json.RawMessage `json:"prediction,omitempty"`
	// WebSearchOptions 联网搜索选项 {search_context_size,user_location}，
	// 原文透传。
	WebSearchOptions json.RawMessage `json:"web_search_options,omitempty"`
	// Store 上游侧留存开关（官方 store：留存这次补全供模型蒸馏与评测）。
	// 三态指针：nil = 没提；显式 false 等同默认。本服务对上游一律不留存，
	// 出站不回写，客户端显式 store:true 的留存意图由 DescribeLossy 报出
	//（与 responses 的 store 同一维度，共用 ir.Request.Store）。
	Store *bool `json:"store,omitempty"`
}

// wireAudioOut 音频输出配置。Voice 两形态（string / {"id":...}）解码侧
// 不挑，统一归一进 IR；回写恒写 string 简形。
type wireAudioOut struct {
	Format string          `json:"format,omitempty"`
	Voice  json.RawMessage `json:"voice,omitempty"`
}

// wireResponseFormat 是结构化输出要求。type 取 text / json_object / json_schema，
// 只有 json_schema 带 json_schema 对象。
type wireResponseFormat struct {
	Type       string          `json:"type"`
	JSONSchema *wireJSONSchema `json:"json_schema,omitempty"`
}

type wireJSONSchema struct {
	Name string `json:"name,omitempty"`
	// Description schema 的自然语言说明（与 responses 的 text.format.
	// description 同键同义，位置嵌套在 json_schema 下）。
	Description string          `json:"description,omitempty"`
	Schema      json.RawMessage `json:"schema,omitempty"`
	Strict      *bool           `json:"strict,omitempty"`
}

// wireStreamOptions 的 include_usage 决定上游是否发 usage 帧。
// 出站一律置 true：用量要上报给调度层，缺了冷却与配额判断就失真。
type wireStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
	// IncludeObfuscation 流式混淆开关。三态指针：显式 false 是「关掉上游
	// 默认开着的混淆保护」，与没提语义不同，两态布尔会把显式 false 吞回
	// 缺省。
	IncludeObfuscation *bool `json:"include_obfuscation,omitempty"`
}

// wireMessage 同时用于请求消息、非流式响应的 message 与流式的 delta。
// 三处字段集合一致，分开建类型只会让编解码各写三遍。
type wireMessage struct {
	Role string `json:"role,omitempty"`
	// Content 可以是字符串、parts 数组或 null。
	Content json.RawMessage `json:"content,omitempty"`
	// ReasoningContent 是各家推理模型放思维链的位置，非 OpenAI 官方字段但已成事实标准。
	ReasoningContent string `json:"reasoning_content,omitempty"`
	// Refusal 模型拒绝作答的正文。与 Content 并列而非互斥：官方在拒绝时把
	// content 置 null、正文放这里，漏读会让拒绝变成一条空消息配一个
	// finish_reason，像成功的空回复。
	Refusal string `json:"refusal,omitempty"`
	// Audio 的请求与响应形状不同：assistant 历史只允许 {id} 引用，完整
	// 响应则必须带 id/data/expires_at/transcript 四键，因此留 RawMessage
	// 延迟到各方向按专用 DTO（audioRef / audioOutput）解码。
	Audio     json.RawMessage `json:"audio,omitempty"`
	ToolCalls []wireToolCall  `json:"tool_calls,omitempty"`
	// FunctionCall 是 tool_calls 的废弃前身（官方标 Deprecated，请求助手
	// 历史、流式 delta、非流式响应三处都还可能携它）。没有建模时
	// json.Unmarshal 静默吞掉，旧兼容上游的函数调用整段蒸发。
	FunctionCall *wireFunctionCall `json:"function_call,omitempty"`
	ToolCallID   string            `json:"tool_call_id,omitempty"`
	Name         string            `json:"name,omitempty"`
	// Annotations 是助手消息正文的来源标注（web 搜索引用）。
	// 偏移量相对于整条消息 content 的拼接文本。
	Annotations []annotation `json:"annotations,omitempty"`

	// reasoningAltDropped 仅由入站 UnmarshalJSON 设置：除胜出的思考字段外，
	// 还有次要思考字段携带未并入胜者的异文（出站 JSON 序列化忽略此未导出字段）。
	reasoningAltDropped bool
	// reasoningEncrypted / reasoningSignature 仅由入站 UnmarshalJSON 设置：
	// reasoning_details 中 Anthropic 形态的 encrypted data 密文与可归属的
	// 单条 thinking 签名，供 IR 还原 redacted_thinking / thinking.signature。
	reasoningEncrypted []string
	reasoningSignature string
	// reasoningResponsesEncrypted 仅由入站 UnmarshalJSON 设置：reasoning_details
	// 中 gAAAA 前缀的 OpenAI Responses 加密推理密文，按 responses 族签名还原，
	// 供 responses 出站回放 encrypted_content（异族出站剥离留注记）。
	reasoningResponsesEncrypted []string
	// reasoningSignedDetails 在 reasoning_details 含 >=2 段各自带合法 Anthropic 签名的
	// 思考正文、且这些正文与最终合并思考正文完全一致时，按原顺序保留每段正文与签名，
	// 避免合并成单个思考块后只能挂一段签名而丢掉其余签名。
	reasoningSignedDetails []signedReasoningDetail
}

// annotation 是消息级来源标注。type 目前只有 url_citation 一种，
// 其余取值（file_citation 等）没有对应子对象，解码时跳过。
type annotation struct {
	Type        string       `json:"type"`
	URLCitation *urlCitation `json:"url_citation,omitempty"`
	// Index 只在流式 delta.annotations 上填：官方 openai SDK 的流式累加器
	// accumulate_delta 把 delta 里的对象数组合并成按 index 寻址的列表，
	// 缺 index 时第二批标注会直接抛 RuntimeError。非流式 message.annotations
	// 保持 nil 不序列化，线格式与官方模型一致。
	Index *int `json:"index,omitempty"`
}

// urlCitation 的偏移量是 rune 下标、半开区间，且没有 omitempty：
// start=0 是合法取值，省略会让 0 与「没有偏移」无法区分。
type urlCitation struct {
	URL string `json:"url"`
	// Title 官方 Chat AnnotationURLCitation 必填（无标题写空串）：省略键会让
	// 官方 ChatCompletion 客户端模型校验直接报 url_citation.title Field required。
	Title      string `json:"title"`
	StartIndex int    `json:"start_index"`
	EndIndex   int    `json:"end_index"`
	CitedText  string `json:"cited_text,omitempty"`
}

type wirePart struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	// Refusal 是官方 type=refusal 内容部件的拒绝正文键（助手消息 content 数组专属）。
	Refusal  string        `json:"refusal,omitempty"`
	ImageURL *wireImageURL `json:"image_url,omitempty"`
	// InputAudio 的 format 是裸格式名（"wav"、"mp3"）而非完整 media type。
	InputAudio *wireInputAudio `json:"input_audio,omitempty"`
	File       *wireFile       `json:"file,omitempty"`
	// PromptCacheBreakpoint 是官方内容 part 的显式缓存断点标记
	// （{"mode":"explicit","ttl":"30m"|"12h"}），同族与 Responses 互投原样保留。
	PromptCacheBreakpoint json.RawMessage `json:"prompt_cache_breakpoint,omitempty"`
	// Raw 同族回写的不透明 part 原文（ir.BlockOpaque）。标 json:"-" 不参与逐字段
	// 序列化：MarshalJSON 见到它就把整个 part 原样吐出去（与 anthropic wireBlock.Raw
	// 同一手法）。逐字段重建会丢掉本协议没建模的 part 型/键。
	Raw json.RawMessage `json:"-"`
}

func promptCacheBreakpointRaw(s string) json.RawMessage {
	if s == "" {
		return nil
	}
	return json.RawMessage(s)
}

// MarshalJSON 有原文的不透明 part 整块原样写出，其余按字段序列化。
func (p wirePart) MarshalJSON() ([]byte, error) {
	if len(p.Raw) > 0 {
		return p.Raw, nil
	}
	type plain wirePart
	return json.Marshal(plain(p))
}

type wireImageURL struct {
	URL string `json:"url"`
	// Detail 决定识别精度与计费档位，不是内容。
	Detail string `json:"detail,omitempty"`
}

// UnmarshalJSON 同时接受对象形态 {"url":…,"detail":…} 与裸字符串形态
// "https://…"。
//
// 字符串形态不是臆造的兼容分支：new-api 把 image_url 声明成 any 再按
// string / map 两路取值，sub2api 的 responses 桥同样 switch 两种类型——
// 历史客户端与部分厂商桥接确实这么发。只认对象时遇到字符串会让整个 part
// 的 json.Unmarshal 失败：若它是消息里唯一的部件，用户的图片连同所在消息
// 一起消失。
func (u *wireImageURL) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		u.URL = s
		return nil
	}
	type plain wireImageURL
	return json.Unmarshal(b, (*plain)(u))
}

type wireInputAudio struct {
	Data   string `json:"data"`
	Format string `json:"format"`
}

// audioRef 是请求侧 assistant 历史消息的音频引用形态：官方只接受 {id}，
// 完整音频数据不在多轮上下文里重复回传。
type audioRef struct {
	ID string `json:"id"`
}

// audioOutput 是响应侧 message.audio 的完整形态。四键都不加 omitempty：
// 官方要求完整音频响应必须带齐 id/data/expires_at/transcript，空值也要写出来。
type audioOutput struct {
	ID         string `json:"id"`
	Data       string `json:"data"`
	ExpiresAt  int64  `json:"expires_at"`
	Transcript string `json:"transcript"`
}

// wireFile 的 FileData 是 data URI。FileID 指向上游文件服务里已存的文件，
// 本服务不解引用，解码时进 Media.FileID、同族编码时原样带回。
type wireFile struct {
	Filename string `json:"filename,omitempty"`
	FileData string `json:"file_data,omitempty"`
	FileID   string `json:"file_id,omitempty"`
}

// wireToolCall 的 Index 只在流式增量里出现，且必须写出：
// 客户端靠它把分片的 arguments 拼回对应的调用，缺了会导致回合中断。
type wireToolCall struct {
	Index    *int             `json:"index,omitempty"`
	ID       string           `json:"id,omitempty"`
	Type     string           `json:"type,omitempty"` // "function" / "custom"
	Function wireFunctionCall `json:"function"`
	// Custom 是 type=custom 的原生载荷（官方
	// ChatCompletionMessageCustomToolCall：custom{name,input}）。没有它时
	// 历史里的 custom 调用只能解成空名函数调用，客户端按函数名路由必然落空。
	Custom *wireCustomCall `json:"custom,omitempty"`
	// ExtraContent 是 Google 官方 OpenAI 兼容层的扩展载荷：
	// extra_content.google/vertex.thought_signature 携带工具调用 thoughtSignature。
	ExtraContent *wireToolExtraContent `json:"extra_content,omitempty"`
	// ProviderSpecificFields 是 LiteLLM 生态的扩展字段槽位，
	// thought_signature 键携带 Gemini 工具调用签名。
	ProviderSpecificFields map[string]json.RawMessage `json:"provider_specific_fields,omitempty"`
}

// wireToolExtraContent Google 官方 OpenAI 兼容层按后端命名空间区分签名
// （AI Studio 在 google 下，Vertex 在 vertex 下，两者签发的签名互不通用，
// 但回原生 Gemini API 时都只认 thoughtSignature 原值本身）。
type wireToolExtraContent struct {
	Google *wireThoughtSigNamespace `json:"google,omitempty"`
	Vertex *wireThoughtSigNamespace `json:"vertex,omitempty"`
}

type wireThoughtSigNamespace struct {
	ThoughtSignature string `json:"thought_signature,omitempty"`
}

// wireCustomCall 自定义工具调用载荷：入参是自由文本，不是 JSON 字符串。
type wireCustomCall struct {
	Name  string `json:"name"`
	Input string `json:"input"`
}

// MarshalJSON custom 调用不带 function 键：值形态的 Function 没有 omitempty
// 可言，序列化出 {"function":{}} 会被严格校验的上游拒掉。
func (tc wireToolCall) MarshalJSON() ([]byte, error) {
	if tc.Type == "custom" {
		return json.Marshal(struct {
			Index                  *int                       `json:"index,omitempty"`
			ID                     string                     `json:"id,omitempty"`
			Type                   string                     `json:"type"`
			Custom                 *wireCustomCall            `json:"custom"`
			ExtraContent           *wireToolExtraContent      `json:"extra_content,omitempty"`
			ProviderSpecificFields map[string]json.RawMessage `json:"provider_specific_fields,omitempty"`
		}{Index: tc.Index, ID: tc.ID, Type: tc.Type, Custom: tc.Custom,
			ExtraContent: tc.ExtraContent, ProviderSpecificFields: tc.ProviderSpecificFields})
	}
	type plain wireToolCall
	return json.Marshal(plain(tc))
}

type wireFunctionCall struct {
	Name string `json:"name,omitempty"`
	// Arguments 是 JSON 字符串（不是对象）。流式期间逐片累积。
	Arguments string `json:"arguments,omitempty"`
	// ProviderSpecificFields 兼容 LiteLLM 把 thought_signature 放在 function 下的形态。
	ProviderSpecificFields map[string]json.RawMessage `json:"provider_specific_fields,omitempty"`
}

type wireTool struct {
	Type     string          `json:"type"`
	Function wireFunctionDef `json:"function"`
	// Custom 是 type=="custom" 的嵌套声明槽（官方 ChatCompletionCustomToolParam：
	// {type:"custom",custom:{name,description,format}}）。名字在 custom.name 而非
	// function.name：跳过不支持类型时注记从这里取名，否则官方形态的注记成了
	// skipped tool ""，客户端无从分辨被丢的是哪一件声明。
	Custom *wireCustomToolDef `json:"custom,omitempty"`
}

// wireCustomToolDef 只取注记点名所需的 name；description/format 随整条声明
// 一并跳过（不支持类型），不在 IR 工具定义里建模。
type wireCustomToolDef struct {
	Name string `json:"name"`
}

type wireFunctionDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
	// Strict 严格 schema 校验开关（官方 FunctionDefinition.strict）。
	Strict *bool `json:"strict,omitempty"`
}

type wireToolChoiceObject struct {
	Type     string `json:"type"`
	Function struct {
		Name string `json:"name"`
	} `json:"function"`
}

// wireResponse 同时解非流式响应与流式 chunk：前者填 Choices[].Message，
// 后者填 Choices[].Delta，其余字段一致。
type wireResponse struct {
	ID      string `json:"id"`
	Object  string `json:"object,omitempty"`
	Created int64  `json:"created,omitempty"`
	// Model 官方 ChatCompletion / ChatCompletionChunk 必填键：上游未给模型名时
	// 写空串也绝不能省略键（同 id 恒写口径），否则官方客户端模型校验报 missing。
	Model   string       `json:"model"`
	Choices []wireChoice `json:"choices"`
	Usage   *wireUsage   `json:"usage,omitempty"`
	// ServiceTier 是上游实际执行的档位，可能低于请求里点的那个。
	ServiceTier string `json:"service_tier,omitempty"`
	// SystemFingerprint 后端配置指纹（系统版本变化信号，排障用）。
	SystemFingerprint string `json:"system_fingerprint,omitempty"`
	// Metadata 是官方非流式 ChatCompletion.metadata（至多 16 对客户端关联键值
	// 的响应回显，与请求侧同源）。此前 wireResponse 未建模该键，json.Unmarshal
	// 静默吞掉——同族往返丢回声、responses 上游投影来的 ClientMetadata 也无处
	// 落脚。落进 ir.Response.ClientMetadata，同族/跨族（responses↔chat 同形）
	// 编码原样带回。注意官方 chat.completion.chunk（流式）没有 metadata 字段，
	// 故本键只在非流式响应对象上出现，omitempty 自然区分。
	Metadata map[string]string `json:"metadata,omitempty"`
	// Moderation 是官方 ChatCompletion.moderation / chat.completion.chunk.
	// moderation（开了 moderated completions 时的输入/输出审核结果回执，流式与
	// 非流式都带）。此前 wireResponse 未建模，审核回执被静默吞掉，客户端无从
	// 门控。原文透传进 ir.Response.ResponsesModeration（IR 的单一审核回执槽位，
	// chat 与 responses 同形共用），编码原样带回。结构属演进中的判别式联合，
	// 不建模只透传。
	Moderation json.RawMessage `json:"moderation,omitempty"`
}

type wireChoice struct {
	Index        int          `json:"index"`
	Message      *wireMessage `json:"message,omitempty"`
	Delta        *wireMessage `json:"delta,omitempty"`
	FinishReason string       `json:"finish_reason,omitempty"`
	// LogProbs 逐 token 对数概率（官方 choice.logprobs，请求侧 logprobs=true
	// 时下发，流式与非流式同槽位）。IR 响应模型没有槽位：只探测计数、
	// 经注记报出，内容不建模。
	LogProbs json.RawMessage `json:"logprobs,omitempty"`
}

type wireUsage struct {
	// prompt_tokens / completion_tokens / total_tokens 在官方 CompletionUsage 中
	// 均必填（0 合法、缺键被 SDK 校验拒收），非流式与流式 chunk 的 usage 同模型。
	// 安全拦截等场景输出 token 为 0，带 omitempty 会把 completion_tokens 吞掉，
	// 让官方 ChatCompletion.model_validate 报 Field required。
	PromptTokens     int64 `json:"prompt_tokens"`
	CompletionTokens int64 `json:"completion_tokens"`
	TotalTokens      int64 `json:"total_tokens"`
	// PromptTokensDetails 是 OpenAI 报缓存命中的位置。
	PromptTokensDetails *wirePromptDetails `json:"prompt_tokens_details,omitempty"`
	// PromptCacheHitTokens 是 DeepSeek 的写法，与上面同义，取其一即可。
	PromptCacheHitTokens int64 `json:"prompt_cache_hit_tokens,omitempty"`
	// CacheReadInputTokens 是照搬 Anthropic 命名的兼容层写法，同为缓存读取量。
	CacheReadInputTokens int64 `json:"cache_read_input_tokens,omitempty"`
	// 缓存写入量：官方位置是 prompt_tokens_details.cache_write_tokens（见
	// wirePromptDetails），下面两个顶层别名是兼容层自造的写法。解码优先取官方
	// 嵌套位，回落到别名；编码两处都写，兼容只认顶层别名的客户端。
	CacheWriteTokens    int64 `json:"cache_write_tokens,omitempty"`
	CacheCreationTokens int64 `json:"cache_creation_tokens,omitempty"`
	// CacheCreationInputTokens 是照搬 Anthropic 命名的顶层缓存写入别名，
	// 与上方 CacheReadInputTokens（cache_read_input_tokens）成对：LiteLLM 对
	// Anthropic 系模型按 prompt_caching 文档在 OpenAI usage 顶层原样返回该键，
	// Databricks 托管 Claude 的 OpenAI 兼容端点也返回顶层 cache_creation_input_tokens。
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens,omitempty"`
	// CompletionTokensDetails 是本协议报推理消耗的位置。
	CompletionTokensDetails *wireCompletionDetails `json:"completion_tokens_details,omitempty"`
}

type wirePromptDetails struct {
	CachedTokens int64 `json:"cached_tokens,omitempty"`
	// AudioTokens 输入音频的 token 量，是 prompt_tokens 的子集。
	AudioTokens int64 `json:"audio_tokens,omitempty"`
	// CacheWriteTokens 缓存写入量的官方位置（prompt_tokens_details 的细分键），
	// 与 anthropic 的 cache_creation_input_tokens、responses 的
	// input_tokens_details.cache_write_tokens 同一位。不读就把对账凭证弄丢。
	CacheWriteTokens int64 `json:"cache_write_tokens,omitempty"`
	// ImageTokens / TextTokens 是输入按模态的细分（官方 prompt_tokens_details
	// 的 image_tokens / text_tokens）。图片与文本单价不同，不读就把多模态
	// 成本归因弄丢，而客户端那侧本来收得到这两个数。
	ImageTokens int64 `json:"image_tokens,omitempty"`
	TextTokens  int64 `json:"text_tokens,omitempty"`
}

// wireCompletionDetails 的 reasoning_tokens 已含在 completion_tokens 内。
type wireCompletionDetails struct {
	ReasoningTokens int64 `json:"reasoning_tokens,omitempty"`
	// AudioTokens 输出音频的 token 量，是 completion_tokens 的子集。
	AudioTokens int64 `json:"audio_tokens,omitempty"`
	// AcceptedPredictionTokens / RejectedPredictionTokens 预测加速
	//（speculative decoding）的命中与拒绝数，同为输出总量的子集。
	AcceptedPredictionTokens int64 `json:"accepted_prediction_tokens,omitempty"`
	RejectedPredictionTokens int64 `json:"rejected_prediction_tokens,omitempty"`
	// TextTokens 输出文本的 token 量（官方 completion_tokens_details 的
	// text_tokens），是 completion_tokens 的子集，与推理/音频并列。
	TextTokens int64 `json:"text_tokens,omitempty"`
}

type wireError struct {
	Message string `json:"message"`
	Type    string `json:"type,omitempty"`
	// Code 各家有时是字符串有时是数字，用 RawMessage 兜住再取文本。
	Code  json.RawMessage `json:"code,omitempty"`
	Param string          `json:"param,omitempty"`
}

type wireErrorEnvelope struct {
	Error wireError `json:"error"`
}

// 角色名。developer 是 system 的新写法，解码时等同处理。
// function 是 tool 的废弃前身（deprecated 函数调用的结果消息，
// 用 name 而非 tool_call_id 标识所应答的函数），解码时配对后等同处理。
const (
	roleSystem    = "system"
	roleDeveloper = "developer"
	roleUser      = "user"
	roleAssistant = "assistant"
	roleTool      = "tool"
	roleFunction  = "function"
)

const (
	partText       = "text"
	partRefusal    = "refusal"
	partImageURL   = "image_url"
	partInputAudio = "input_audio"
	partFile       = "file"
)

// doneSentinel 是本协议的流终止标记，不是 JSON。
const doneSentinel = "[DONE]"

const chunkObject = "chat.completion.chunk"
