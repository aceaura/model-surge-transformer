package gemini

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// wireRequest 是 generateContent 的请求体。
//
// 注意没有 model 字段：模型名在 URL 路径里。也没有 stream 字段：
// 流式由 :streamGenerateContent 方法名加 alt=sse 决定。
type wireRequest struct {
	Contents []wireContent `json:"contents"`
	// SystemInstruction 系统提示槽位；空 system 时省略键。
	SystemInstruction *wireContent     `json:"systemInstruction,omitempty"`
	Tools             []wireTools      `json:"tools,omitempty"`
	ToolConfig        *wireToolConfig  `json:"toolConfig,omitempty"`
	GenerationConfig  *wireGenerateCfg `json:"generationConfig,omitempty"`
	// ServiceTier 是 Gemini 请求级 serviceTier（flex/standard/priority）：
	// google-genai GenerateContentConfig.service_tier 序列化在 body 顶层，
	// 不在 generationConfig 下。
	ServiceTier string `json:"serviceTier,omitempty"`
	// Labels 是 Gemini GenerateContentRequest.labels：官方序列化在请求体顶层
	// （google-genai _GenerateContentConfig_to_mldev 把 config.labels 放到 parent['labels']），
	// 不在 generationConfig 内。
	Labels map[string]string `json:"labels,omitempty"`
	// 没有 safetySettings 槽位：IR 无安全阈值维度，入站三协议也没有
	// 对应参数，留着就是一个永远为空的死键。风控偏好属于调度层与
	// 上游账号配置，不经本服务转发。
}

// wireContent 的 Role 只有 user 与 model 两种，没有 system：
// 系统提示走 systemInstruction，工具结果算作 user 说的话。
type wireContent struct {
	Role  string     `json:"role,omitempty"`
	Parts []wirePart `json:"parts"`
}

// wirePart 是判别式联合体，但判别位不是一个 type 字段而是「哪个字段非空」。
// Thought 是布尔标记而非独立的 part 类型：带 thought:true 的 text part
// 就是推理内容。
type wirePart struct {
	Text             string            `json:"text,omitempty"`
	Thought          bool              `json:"thought,omitempty"`
	InlineData       *wireBlob         `json:"inlineData,omitempty"`
	FileData         *wireFileData     `json:"fileData,omitempty"`
	FunctionCall     *wireFunctionCall `json:"functionCall,omitempty"`
	FunctionResponse *wireFunctionResp `json:"functionResponse,omitempty"`
	// ThoughtSignature 是 gemini 的推理签名，只对本族有效。
	ThoughtSignature string `json:"thoughtSignature,omitempty"`
	// VideoMetadata / MediaResolution 是官方 Part 级附属元数据：位于数据 oneof
	// 之外，与 inlineData / fileData 同 part 并列出现（不单独构成一种 part）。
	VideoMetadata   *wirePartVideoMetadata   `json:"videoMetadata,omitempty"`
	MediaResolution *wirePartMediaResolution `json:"mediaResolution,omitempty"`
	// unknownKeys 收下本结构没建模的 part 字段名（executableCode /
	// codeExecutionResult / videoMetadata / 以及未来新增的种类）。gemini 的
	// part 是「哪个字段非空」的判别式联合体，未建模的种类解完就凭空消失；
	// 记下键名，解码侧才能报出「丢了个未识别的 part」而不是静默跳过。
	unknownKeys []string `json:"-"`
	// unknownNonNullKeys 是 unknownKeys 中值非 null 的子集。protojson 里 null
	// 等价「未设」，是空壳不算真载荷；已知内容 part 上的附属元数据键
	// （speechMetadata / partMetadata / audioTranscription 等）只有非 null 才
	// 构成被静默丢弃的真实信息，经 auxiliaryUnknownKeys 判据供解码侧报损。
	unknownNonNullKeys []string `json:"-"`
	// raw 保存入站解码时的原始 JSON，供同族不透明 part 逐字回放；
	// 出站编码器自行构造的 wirePart 此字段为空，走常规字段序列化。
	raw json.RawMessage `json:"-"`
}

// MarshalJSON 优先输出同族不透明 part 的原始字节，其余按已建模字段输出。
func (p wirePart) MarshalJSON() ([]byte, error) {
	if len(p.raw) > 0 {
		return p.raw, nil
	}
	type plain wirePart
	return json.Marshal(plain(p))
}

// knownPartKeys 是 wirePart 已建模的字段名（含 protojson 允许的 snake_case 原名），
// 用于从原始 JSON 里挑出未知键。
var knownPartKeys = map[string]bool{
	"text": true, "thought": true, "inlineData": true, "fileData": true,
	"functionCall": true, "functionResponse": true, "thoughtSignature": true,
	"inline_data": true, "file_data": true, "function_call": true,
	"function_response": true, "thought_signature": true,
	"videoMetadata": true, "mediaResolution": true, "media_resolution": true,
	"video_metadata": true,
}

// wirePartVideoMetadata 对应官方 Part.videoMetadata（VideoMetadata）。
// StartOffset/EndOffset 是 protobuf Duration：protojson 多为 "10s" 字符串，
// 也允许 {"seconds":...,"nanos":...} 对象；用 RawMessage 两种形态原样保留回发。
type wirePartVideoMetadata struct {
	FPS         *float64        `json:"fps,omitempty"`
	EndOffset   json.RawMessage `json:"endOffset,omitempty"`
	StartOffset json.RawMessage `json:"startOffset,omitempty"`
	// ContentLayers 是官方 VideoMetadata.content_layers（list[VideoMetadataContentLayer]，
	// 取值 FRAMES / AUDIO / TRANSCRIPT / CONTENT_LAYER_UNSPECIFIED）：客户端指定
	// 从视频里抽取哪些内容层回喂模型，缺席/空表按官方默认 [FRAMES, AUDIO]。此前
	// 本结构只建模 fps/startOffset/endOffset，content_layers 入站解完即凭空消失，
	// 同族 gemini 往返只剩 fps、模型按默认层处理而非客户端指定的 TRANSCRIPT 等，
	// 且无任何注记（跨族 videoMetadata 维度注记只在 name!=gemini 触发）。收下并
	// 随 IR.Media.VideoMetadata 规范化 JSON 透传，同族往返保全；omitempty 让空表
	// 与缺席同归（官方语义等价），跨族仍由既有 videoMetadata/mediaResolution 维度注记报损。
	ContentLayers []string `json:"contentLayers,omitempty"`
}

// UnmarshalJSON 兼容内层 start_offset / end_offset 蛇形别名，camelCase 优先。
// 官方 google-genai Python SDK（3.12.0 MockTransport 真实抓包）顶层外键发
// camelCase 的 videoMetadata，但内层 Duration 按 model_dump 原样发
// {"fps":2.0,"start_offset":"5s","end_offset":"10s"}。只认 startOffset/endOffset
// 会让裁剪区间整段静默丢失——同族往返只剩 fps，模型看到整段视频而非客户端
// 指定的片段。与 wirePartMediaResolution 的 num_tokens 双名兼容同口径；只影响
// 反序列化，出站 marshal 仍按 camelCase 归一。
func (v *wirePartVideoMetadata) UnmarshalJSON(data []byte) error {
	type plain wirePartVideoMetadata
	var aux struct {
		plain
		StartOffsetSnake   json.RawMessage `json:"start_offset"`
		EndOffsetSnake     json.RawMessage `json:"end_offset"`
		ContentLayersSnake []string        `json:"content_layers"`
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	*v = wirePartVideoMetadata(aux.plain)
	if len(v.StartOffset) == 0 {
		v.StartOffset = aux.StartOffsetSnake
	}
	if len(v.EndOffset) == 0 {
		v.EndOffset = aux.EndOffsetSnake
	}
	// content_layers 蛇形别名同口径兼容（camelCase contentLayers 优先）：官方
	// SDK 内层按 model_dump 发蛇形 content_layers，protojson 客户端发 camelCase。
	if v.ContentLayers == nil {
		v.ContentLayers = aux.ContentLayersSnake
	}
	return nil
}

// wirePartMediaResolution 对应官方 Part.mediaResolution（PartMediaResolution）。
type wirePartMediaResolution struct {
	Level     string `json:"level,omitempty"`
	NumTokens *int32 `json:"numTokens,omitempty"`
}

// UnmarshalJSON 兼容内层 num_tokens 蛇形别名，camelCase 优先。
func (m *wirePartMediaResolution) UnmarshalJSON(data []byte) error {
	type plain wirePartMediaResolution
	var aux struct {
		plain
		NumTokensSnake *int32 `json:"num_tokens"`
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	*m = wirePartMediaResolution(aux.plain)
	if m.NumTokens == nil {
		m.NumTokens = aux.NumTokensSnake
	}
	return nil
}

// UnmarshalJSON 在按已建模字段解码之外，额外扫一遍顶层键挑出未建模的种类。
// protojson 允许 camelCase 与 snake_case 原名：客户端直接拿官方 types.Content
// 的 model_dump() 结果发请求时会带 function_call / thought_signature / inline_data
// 等蛇形 part 键；camelCase 优先，且这些键不算未知内容（不误造 BlockOpaque）。
func (p *wirePart) UnmarshalJSON(data []byte) error {
	// 别名类型避免递归调用本方法。
	type plain wirePart
	var aux struct {
		plain
		InlineDataSnake       *wireBlob                `json:"inline_data"`
		FileDataSnake         *wireFileData            `json:"file_data"`
		FunctionCallSnake     *wireFunctionCall        `json:"function_call"`
		FunctionResponseSnake *wireFunctionResp        `json:"function_response"`
		ThoughtSigSnake       string                   `json:"thought_signature"`
		MediaResSnake         *wirePartMediaResolution `json:"media_resolution"`
		VideoMetaSnake        *wirePartVideoMetadata   `json:"video_metadata"`
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	pl := aux.plain
	if pl.InlineData == nil {
		pl.InlineData = aux.InlineDataSnake
	}
	if pl.FileData == nil {
		pl.FileData = aux.FileDataSnake
	}
	if pl.FunctionCall == nil {
		pl.FunctionCall = aux.FunctionCallSnake
	}
	if pl.FunctionResponse == nil {
		pl.FunctionResponse = aux.FunctionResponseSnake
	}
	if pl.ThoughtSignature == "" {
		pl.ThoughtSignature = aux.ThoughtSigSnake
	}
	if pl.MediaResolution == nil {
		pl.MediaResolution = aux.MediaResSnake
	}
	if pl.VideoMetadata == nil {
		pl.VideoMetadata = aux.VideoMetaSnake
	}
	*p = wirePart(pl)
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	for k := range raw {
		if !knownPartKeys[k] {
			p.unknownKeys = append(p.unknownKeys, k)
			if string(raw[k]) != "null" {
				p.unknownNonNullKeys = append(p.unknownNonNullKeys, k)
			}
		}
	}
	sort.Strings(p.unknownKeys)
	sort.Strings(p.unknownNonNullKeys)
	if p.hasUnknownContent() {
		p.raw = append([]byte(nil), data...)
	}
	return nil
}

// hasUnknownContent 报告这个 part 是否只携带了未建模的字段——即本服务识别
// 不出任何已知内容，是个会被静默丢掉的未知 part 种类。带任一已知内容的 part
// 不算（它已被正常解码，未知键只是附带的次要信息）。
func (p wirePart) hasUnknownContent() bool {
	return len(p.unknownKeys) > 0 &&
		p.Text == "" && !p.Thought &&
		p.InlineData == nil && p.FileData == nil &&
		p.FunctionCall == nil && p.FunctionResponse == nil
}

// auxiliaryUnknownKeys 返回「已知内容会被转发的 part 上、值非 null 的未建模附属键」。
// 官方 Part 在数据 oneof（text/inlineData/functionCall...）之外还可并列携带
// speechMetadata / partMetadata / audioTranscription / toolCall / toolResponse 等
// 附属元数据（google-genai types.Part：speech_metadata「May be set alongside text」）。
// text/thought/functionCall/functionResponse 这类 part 的已知内容照常解码转发，
// 附属键却无 IR 槽位被静默丢弃、零注记——与纯未知 part（hasUnknownContent，整 part
// 由 DroppedUnknownPartsNote 报出）分账。纯媒体 part（仅 inlineData/fileData）整 part
// 已由 droppedResponseMediaNote 报出，附属键随 part 一并丢弃已被覆盖，不重复报。
// null 值是空壳（protojson null=未设）不算真载荷。
func (p wirePart) auxiliaryUnknownKeys() []string {
	if p.Text == "" && !p.Thought && p.FunctionCall == nil && p.FunctionResponse == nil {
		return nil
	}
	return p.unknownNonNullKeys
}

type wireBlob struct {
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
	// DisplayName 是官方 Blob.displayName（可选，"the name used to refer to this
	// blob to the model, e.g. my_blob.png"）。承载 IR Media.Name（附件文件名）：
	// chat 的 file.filename / responses 的 input_file.filename 由客户端设入，此前
	// gemini 出站整条丢弃、无注记——文件名对文档类附件是有语义的（模型据此区分
	// 多个附件）。omitempty：异族来源或无文件名的媒体给不出非空值，自然不写。
	DisplayName string `json:"displayName,omitempty"`
}

// UnmarshalJSON 同时接受 camelCase 与 snake_case 内层键：官方 google-genai
// Python SDK（v3.12.0 真实抓包）顶层 parts[].inlineData 外键是 camelCase，
// 但 Blob 内层按 model_dump 原样发 {"data":"...","mime_type":"image/png"}。
// 只认 mimeType 会让 MediaType 为空、媒体块被误分类成 file。
func (b *wireBlob) UnmarshalJSON(data []byte) error {
	type plain wireBlob
	var aux struct {
		plain
		MimeTypeSnake    string `json:"mime_type"`
		DisplayNameSnake string `json:"display_name"`
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	*b = wireBlob(aux.plain)
	if b.MimeType == "" {
		b.MimeType = aux.MimeTypeSnake
	}
	if b.DisplayName == "" {
		b.DisplayName = aux.DisplayNameSnake
	}
	return nil
}

type wireFileData struct {
	MimeType string `json:"mimeType,omitempty"`
	FileURI  string `json:"fileUri"`
	// DisplayName 官方 FileData.displayName（可选，"the name used to refer to this
	// file to the model, e.g. my_file.pdf"），与 wireBlob 同维，承载 Media.Name。
	DisplayName string `json:"displayName,omitempty"`
}

// UnmarshalJSON 与 wireBlob 同理：官方 google-genai Python SDK 在顶层
// parts[].fileData 内层原样发 file_uri / mime_type / display_name（v3.12.0
// 真实抓包证实），FileURI 读不到会让文件附件丢失 URL 载荷。
func (f *wireFileData) UnmarshalJSON(data []byte) error {
	type plain wireFileData
	var aux struct {
		plain
		MimeTypeSnake    string `json:"mime_type"`
		FileURISnake     string `json:"file_uri"`
		DisplayNameSnake string `json:"display_name"`
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	*f = wireFileData(aux.plain)
	if f.MimeType == "" {
		f.MimeType = aux.MimeTypeSnake
	}
	if f.FileURI == "" {
		f.FileURI = aux.FileURISnake
	}
	if f.DisplayName == "" {
		f.DisplayName = aux.DisplayNameSnake
	}
	return nil
}

// wireFunctionCall 的 id 可选，多数版本只有函数名。这是本协议与另外三个的关键差异：
// 工具结果常靠函数名而非 id 回指，所以编码请求时要把 IR 的 id 翻回名字，
// 解码响应时要为调用合成一个 id。
type wireFunctionCall struct {
	Name string          `json:"name"`
	Args json.RawMessage `json:"args,omitempty"`
	// ID 是较新版本可选返回的调用标识。有就用，没有才合成。
	ID string `json:"id,omitempty"`
	// PartialArgs / WillContinue 是 Vertex/Gemini progressive tool streaming 的
	// 增量参数分片：首片带 name + partialArgs（或仅 name + willContinue:true），
	// 后续无名帧只带 partialArgs 续写，空壳或 willContinue:false 表示收尾。
	PartialArgs  []wirePartialArg `json:"partialArgs,omitempty"`
	WillContinue *bool            `json:"willContinue,omitempty"`
}

// wirePartialArg 是 functionCall.partialArgs 的一个 JSON 路径子段。
// stringValue / numberValue / boolValue 用指针区分「缺省」与空值（空串续片合法）；
// nullValue 是 Google 空值枚举占位，只要键存在即代表 null（记 hasNull）。
type wirePartialArg struct {
	JSONPath     string   `json:"jsonPath"`
	StringValue  *string  `json:"stringValue,omitempty"`
	NumberValue  *float64 `json:"numberValue,omitempty"`
	BoolValue    *bool    `json:"boolValue,omitempty"`
	WillContinue *bool    `json:"willContinue,omitempty"`
	hasNull      bool
}

// UnmarshalJSON 同时接受 camelCase（官方 Gemini/Vertex）与 snake_case
// （部分网关/SDK 序列化形态）两种键名。
func (w *wireFunctionCall) UnmarshalJSON(data []byte) error {
	type plain wireFunctionCall
	var pl plain
	if err := json.Unmarshal(data, &pl); err != nil {
		return err
	}
	*w = wireFunctionCall(pl)
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if w.PartialArgs == nil {
		if v, ok := raw["partial_args"]; ok {
			_ = json.Unmarshal(v, &w.PartialArgs)
		}
	}
	if w.WillContinue == nil {
		if v, ok := raw["will_continue"]; ok {
			_ = json.Unmarshal(v, &w.WillContinue)
		}
	}
	return nil
}

func (p *wirePartialArg) UnmarshalJSON(data []byte) error {
	type plain wirePartialArg
	var pl plain
	if err := json.Unmarshal(data, &pl); err != nil {
		return err
	}
	*p = wirePartialArg(pl)
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if p.JSONPath == "" {
		if v, ok := raw["json_path"]; ok {
			_ = json.Unmarshal(v, &p.JSONPath)
		}
	}
	if p.StringValue == nil {
		if v, ok := raw["string_value"]; ok {
			_ = json.Unmarshal(v, &p.StringValue)
		}
	}
	if p.NumberValue == nil {
		if v, ok := raw["number_value"]; ok {
			_ = json.Unmarshal(v, &p.NumberValue)
		}
	}
	if p.BoolValue == nil {
		if v, ok := raw["bool_value"]; ok {
			_ = json.Unmarshal(v, &p.BoolValue)
		}
	}
	if p.WillContinue == nil {
		if v, ok := raw["will_continue"]; ok {
			_ = json.Unmarshal(v, &p.WillContinue)
		}
	}
	_, hasCamelNull := raw["nullValue"]
	_, hasSnakeNull := raw["null_value"]
	p.hasNull = hasCamelNull || hasSnakeNull
	return nil
}

type wireFunctionResp struct {
	Name string `json:"name"`
	// Response 必须是对象。纯文本结果要包一层。
	Response json.RawMessage `json:"response"`
	ID       string          `json:"id,omitempty"`
	// Parts 是 Gemini 3 多模态工具结果（FunctionResponse.parts）的附件位：
	// inlineData / fileData 与响应正文并列携带图片、PDF 等媒体。
	// 出站 wrapResponse 不填此字段（omitempty 省略），行为不变。
	Parts []wireFunctionResponsePart `json:"parts,omitempty"`
}

// wireFunctionResponsePart 对应官方 types.FunctionResponsePart 的媒体子集；
// 未建模的元数据字段（mediaProcessing / mediaResolution 等）不参与内容表达。
type wireFunctionResponsePart struct {
	InlineData *wireBlob     `json:"inlineData,omitempty"`
	FileData   *wireFileData `json:"fileData,omitempty"`
}

// UnmarshalJSON 同时兼容 camelCase（protojson 标准）与 snake_case（Google 服务器
// 同样接受的 proto 原始字段名）。官方 google-genai Python SDK 对 FunctionResponse
// 外层转 camelCase、对嵌套 parts 却按 model_dump 原样发出 inline_data / file_data /
// mime_type / file_uri / display_name——只认 camelCase 会把真实客户端的附件整块丢掉。
func (p *wireFunctionResponsePart) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	pick := func(camel, snake string, dst any) {
		v, ok := raw[camel]
		if !ok {
			v, ok = raw[snake]
		}
		if ok && len(v) > 0 {
			_ = json.Unmarshal(v, dst)
		}
	}
	var blob *struct {
		MimeType    string `json:"mimeType"`
		MimeTypeSnk string `json:"mime_type"`
		Data        string `json:"data"`
		Name        string `json:"displayName"`
		NameSnk     string `json:"display_name"`
	}
	pick("inlineData", "inline_data", &blob)
	if blob != nil {
		mt := blob.MimeType
		if mt == "" {
			mt = blob.MimeTypeSnk
		}
		dn := blob.Name
		if dn == "" {
			dn = blob.NameSnk
		}
		p.InlineData = &wireBlob{MimeType: mt, Data: blob.Data, DisplayName: dn}
	}
	var fd *struct {
		FileURI     string `json:"fileUri"`
		FileURISnk  string `json:"file_uri"`
		MimeType    string `json:"mimeType"`
		MimeTypeSnk string `json:"mime_type"`
		Name        string `json:"displayName"`
		NameSnk     string `json:"display_name"`
	}
	pick("fileData", "file_data", &fd)
	if fd != nil {
		uri := fd.FileURI
		if uri == "" {
			uri = fd.FileURISnk
		}
		mt := fd.MimeType
		if mt == "" {
			mt = fd.MimeTypeSnk
		}
		dn := fd.Name
		if dn == "" {
			dn = fd.NameSnk
		}
		p.FileData = &wireFileData{FileURI: uri, MimeType: mt, DisplayName: dn}
	}
	return nil
}

type wireTools struct {
	FunctionDeclarations []wireFunctionDecl `json:"functionDeclarations,omitempty"`
}

type wireFunctionDecl struct {
	Name                 string          `json:"name"`
	Description          string          `json:"description,omitempty"`
	Parameters           json.RawMessage `json:"parameters,omitempty"`
	ParametersJSONSchema json.RawMessage `json:"parametersJsonSchema,omitempty"`
	// Response / ResponseJSONSchema 是官方 FunctionDeclaration 的工具返回类型
	// 声明（OpenAPI response 轨与标准 responseJsonSchema 轨，互斥）。
	Response           json.RawMessage `json:"response,omitempty"`
	ResponseJSONSchema json.RawMessage `json:"responseJsonSchema,omitempty"`
}

// UnmarshalJSON 兼容 protojson 的 parameters_json_schema / response_json_schema 原名。
func (d *wireFunctionDecl) UnmarshalJSON(data []byte) error {
	type plain wireFunctionDecl
	var aux struct {
		plain
		ParametersJSONSchemaSnake json.RawMessage `json:"parameters_json_schema"`
		ResponseJSONSchemaSnake   json.RawMessage `json:"response_json_schema"`
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	*d = wireFunctionDecl(aux.plain)
	if len(d.ParametersJSONSchema) == 0 {
		d.ParametersJSONSchema = aux.ParametersJSONSchemaSnake
	}
	if len(d.ResponseJSONSchema) == 0 {
		d.ResponseJSONSchema = aux.ResponseJSONSchemaSnake
	}
	return nil
}

type wireToolConfig struct {
	FunctionCallingConfig *wireFuncCallCfg `json:"functionCallingConfig,omitempty"`
	// RetrievalConfig 只用于报出丢弃注记：IR 没有检索位置/语言偏置维度
	// （官方 google-genai types.RetrievalConfig：lat_lng={latitude,longitude} /
	// language_code），与 safetySettings 同纪律——收下、不转发、报出。
	// 原文透传不解析进类型化结构，键名兼容在注记函数里做。
	RetrievalConfig json.RawMessage `json:"retrievalConfig,omitempty"`
	// IncludeServerSideToolInvocations 只用于报出丢弃注记：官方
	// types.ToolConfig.include_server_side_tool_invocations（bool）要求把服务端
	// 工具调用与响应一并回进 Content 供客户端观察，IR 没有这一可见性维度。
	// 与 RetrievalConfig 同纪律——收下、不转发、报出。原文透传不解析进类型化
	// 结构（保持严格增量：非 bool 的畸形值不引入新的拒收路径），键名兼容在
	// 注记函数里做。出站 encodeToolConfig 只重建 functionCallingConfig，本字段
	// 恒 nil，omitempty 自然不写。
	IncludeServerSideToolInvocations json.RawMessage `json:"includeServerSideToolInvocations,omitempty"`
}

// UnmarshalJSON 同时接受 functionCallingConfig / function_calling_config，
// camelCase 优先（Google proto transcoding 两种键名都合法）。
// retrievalConfig / retrieval_config 与 includeServerSideToolInvocations /
// include_server_side_tool_invocations 同款双名兼容。
func (c *wireToolConfig) UnmarshalJSON(data []byte) error {
	type plain wireToolConfig
	var aux struct {
		plain
		FunctionCallingConfigSnake            *wireFuncCallCfg `json:"function_calling_config"`
		RetrievalConfigSnake                  json.RawMessage  `json:"retrieval_config"`
		IncludeServerSideToolInvocationsSnake json.RawMessage  `json:"include_server_side_tool_invocations"`
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	*c = wireToolConfig(aux.plain)
	if c.FunctionCallingConfig == nil && aux.FunctionCallingConfigSnake != nil {
		c.FunctionCallingConfig = aux.FunctionCallingConfigSnake
	}
	if len(c.RetrievalConfig) == 0 && len(aux.RetrievalConfigSnake) > 0 {
		c.RetrievalConfig = aux.RetrievalConfigSnake
	}
	if len(c.IncludeServerSideToolInvocations) == 0 && len(aux.IncludeServerSideToolInvocationsSnake) > 0 {
		c.IncludeServerSideToolInvocations = aux.IncludeServerSideToolInvocationsSnake
	}
	return nil
}

type wireFuncCallCfg struct {
	// Mode 取 AUTO / ANY / NONE，大写是协议要求。
	Mode                 string   `json:"mode,omitempty"`
	AllowedFunctionNames []string `json:"allowedFunctionNames,omitempty"`
}

// UnmarshalJSON 同时接受 allowedFunctionNames / allowed_function_names，camelCase 优先。
func (c *wireFuncCallCfg) UnmarshalJSON(data []byte) error {
	type plain wireFuncCallCfg
	var aux struct {
		plain
		AllowedFunctionNamesSnake []string `json:"allowed_function_names"`
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	*c = wireFuncCallCfg(aux.plain)
	if c.AllowedFunctionNames == nil && aux.AllowedFunctionNamesSnake != nil {
		c.AllowedFunctionNames = append([]string(nil), aux.AllowedFunctionNamesSnake...)
	}
	return nil
}

type wireGenerateCfg struct {
	MaxOutputTokens *int            `json:"maxOutputTokens,omitempty"`
	Temperature     *float64        `json:"temperature,omitempty"`
	TopP            *float64        `json:"topP,omitempty"`
	TopK            *int            `json:"topK,omitempty"`
	StopSequences   []string        `json:"stopSequences,omitempty"`
	ThinkingConfig  *wireThinkinCfg `json:"thinkingConfig,omitempty"`
	// CandidateCount 对应 OpenAI 的 n。
	CandidateCount *int `json:"candidateCount,omitempty"`
	// ResponseLogprobs 是开关，Logprobs 是每 token 返回几个候选。
	// 本协议把两件事分成两个字段，与 chat_completions 的
	// logprobs / top_logprobs 一一对应。
	ResponseLogprobs *bool `json:"responseLogprobs,omitempty"`
	Logprobs         *int  `json:"logprobs,omitempty"`
	// ResponseMimeType 为 application/json 即要求 JSON 输出；
	// ResponseSchema 进一步约束结构，给了它就必须同时给 mimeType。
	ResponseMimeType   string          `json:"responseMimeType,omitempty"`
	ResponseSchema     json.RawMessage `json:"responseSchema,omitempty"`
	ResponseJSONSchema json.RawMessage `json:"responseJsonSchema,omitempty"`
	// Seed 与两个惩罚项与 OpenAI 同义、同量纲，只是键名是驼峰。
	Seed             *int     `json:"seed,omitempty"`
	PresencePenalty  *float64 `json:"presencePenalty,omitempty"`
	FrequencyPenalty *float64 `json:"frequencyPenalty,omitempty"`
	// ResponseModalities 与 SpeechConfig 只作入站解码使用，出站编码器从不填，
	// omitempty 保证出站请求字节不变。跨族有损说明仍由 DescribeLossy 负责。
	ResponseModalities []string          `json:"responseModalities,omitempty"`
	SpeechConfig       *wireSpeechConfig `json:"speechConfig,omitempty"`
	// AudioTimestamp / EnableAffectiveDialog / MediaResolution 是较新的
	// generationConfig 级生成旋钮（官方 google-genai GenerationConfig 证实：
	// audio_timestamp bool、enable_affective_dialog bool、media_resolution
	// MediaResolution 枚举）。与 ResponseModalities/SpeechConfig 同纪律：只作
	// 入站解码报出丢弃，IR 无对应维度，出站编码器从不填，omitempty 保证出站
	// 请求字节不变。注意 mediaResolution 这里是 generationConfig 级（全局默认），
	// 与 Part 级 wirePart.MediaResolution 是两条独立维度。
	AudioTimestamp        *bool  `json:"audioTimestamp,omitempty"`
	EnableAffectiveDialog *bool  `json:"enableAffectiveDialog,omitempty"`
	MediaResolution       string `json:"mediaResolution,omitempty"`
	// ImageConfig 是 generationConfig.imageConfig（官方 GenerateContentConfig.
	// image_config → ImageConfig：aspectRatio/imageSize/personGeneration 等图像
	// 生成调参）。只作入站解码探测：IR 没有图像生成维度，跨族（乃至同族）转发
	// 都表达不了，故收下原文、不转发，按 键=值 报一条可去重丢弃注记（与
	// safetySettings/cachedContent 同纪律）。出站编码器从不填，omitempty 保证
	// 出站请求字节不变。json.RawMessage 保留 camel/snake 两种子键原样供探测。
	ImageConfig json.RawMessage `json:"imageConfig,omitempty"`
}

// wireSpeechConfig 是 generationConfig.speechConfig 的入站子集。
// google-genai Python SDK v3.12.0 实测外层键为 speechConfig，而内层发 proto
// snake_case（voice_config.prebuilt_voice_config.voice_name），两层键都必须收。
type wireSpeechConfig struct {
	VoiceConfig      *wireVoiceConfig `json:"voiceConfig"`
	VoiceConfigSnake *wireVoiceConfig `json:"voice_config"`
}

type wireVoiceConfig struct {
	PrebuiltVoiceConfig          *wirePrebuiltVoiceConfig `json:"prebuiltVoiceConfig"`
	PrebuiltVoiceConfigSnake     *wirePrebuiltVoiceConfig `json:"prebuilt_voice_config"`
	MultiSpeakerVoiceConfig      json.RawMessage          `json:"multiSpeakerVoiceConfig"`
	MultiSpeakerVoiceConfigSnake json.RawMessage          `json:"multi_speaker_voice_config"`
}

type wirePrebuiltVoiceConfig struct {
	VoiceName      string `json:"voiceName"`
	VoiceNameSnake string `json:"voice_name"`
}

// UnmarshalJSON 兼容 Google protojson 同时允许的 lowerCamelCase 与 proto
// snake_case 字段名（bifrost/litellm 入站同样接受 generation_config /
// max_output_tokens / thinking_config 等蛇形键）。camelCase 优先，
// 仅反序列化生效，不影响出站 Marshal 的 camelCase 字节。
func (c *wireGenerateCfg) UnmarshalJSON(data []byte) error {
	type plain wireGenerateCfg
	var aux struct {
		plain
		MaxOutputTokensSnake *int     `json:"max_output_tokens"`
		TopPSnake            *float64 `json:"top_p"`
		// 同名 JSON tag 的外层字段优先于嵌入 plain 内的 *int 字段：
		// 官方 google-genai SDK 的 top_k 注解是 Optional[float]，线上发 "topK":40.0。
		TopKFloat                  json.RawMessage   `json:"topK"`
		TopKSnake                  json.RawMessage   `json:"top_k"`
		StopSequencesSnake         []string          `json:"stop_sequences"`
		ThinkingConfigSnake        *wireThinkinCfg   `json:"thinking_config"`
		CandidateCountSnake        *int              `json:"candidate_count"`
		ResponseLogprobsSnake      *bool             `json:"response_logprobs"`
		ResponseMimeTypeSnake      string            `json:"response_mime_type"`
		ResponseSchemaSnake        json.RawMessage   `json:"response_schema"`
		ResponseJSONSchemaSnk      json.RawMessage   `json:"response_json_schema"`
		PresencePenaltySnake       *float64          `json:"presence_penalty"`
		FrequencyPenaltySnake      *float64          `json:"frequency_penalty"`
		ResponseModalitiesSnake    []string          `json:"response_modalities"`
		SpeechConfigSnake          *wireSpeechConfig `json:"speech_config"`
		AudioTimestampSnake        *bool             `json:"audio_timestamp"`
		EnableAffectiveDialogSnake *bool             `json:"enable_affective_dialog"`
		MediaResolutionSnake       string            `json:"media_resolution"`
		ImageConfigSnake           json.RawMessage   `json:"image_config"`
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	*c = wireGenerateCfg(aux.plain)
	if c.MaxOutputTokens == nil {
		c.MaxOutputTokens = aux.MaxOutputTokensSnake
	}
	if c.TopP == nil {
		c.TopP = aux.TopPSnake
	}
	topKRaw := aux.TopKFloat
	if len(topKRaw) == 0 {
		topKRaw = aux.TopKSnake
	}
	if len(topKRaw) > 0 {
		topK, err := parseGeminiIntLike(topKRaw)
		if err != nil {
			return err
		}
		c.TopK = topK
	}
	if c.StopSequences == nil && aux.StopSequencesSnake != nil {
		c.StopSequences = append([]string(nil), aux.StopSequencesSnake...)
	}
	if c.ThinkingConfig == nil {
		c.ThinkingConfig = aux.ThinkingConfigSnake
	}
	if c.CandidateCount == nil {
		c.CandidateCount = aux.CandidateCountSnake
	}
	if c.ResponseLogprobs == nil {
		c.ResponseLogprobs = aux.ResponseLogprobsSnake
	}
	if c.ResponseMimeType == "" {
		c.ResponseMimeType = aux.ResponseMimeTypeSnake
	}
	if len(c.ResponseSchema) == 0 {
		c.ResponseSchema = aux.ResponseSchemaSnake
	}
	if len(c.ResponseJSONSchema) == 0 {
		c.ResponseJSONSchema = aux.ResponseJSONSchemaSnk
	}
	if c.PresencePenalty == nil {
		c.PresencePenalty = aux.PresencePenaltySnake
	}
	if c.FrequencyPenalty == nil {
		c.FrequencyPenalty = aux.FrequencyPenaltySnake
	}
	if c.ResponseModalities == nil {
		c.ResponseModalities = aux.ResponseModalitiesSnake
	}
	if c.SpeechConfig == nil {
		c.SpeechConfig = aux.SpeechConfigSnake
	}
	if c.AudioTimestamp == nil {
		c.AudioTimestamp = aux.AudioTimestampSnake
	}
	if c.EnableAffectiveDialog == nil {
		c.EnableAffectiveDialog = aux.EnableAffectiveDialogSnake
	}
	if c.MediaResolution == "" {
		c.MediaResolution = aux.MediaResolutionSnake
	}
	if len(c.ImageConfig) == 0 {
		c.ImageConfig = aux.ImageConfigSnake
	}
	return nil
}

// parseGeminiIntLike 解析 proto int32 值：接受整数（40）或等值浮点（40.0），
// 非数值 JSON 返回错误由入站解码统一包成 400。
// 带小数部分的值（40.5）与超出 int32 值域的值（1e30）同样返回错误：
// protojson 对 int32 字段拒收这两类，上游回 400 INVALID_ARGUMENT。
// 此前用 math.Round 静默取整会把客户端的采样参数悄悄改写（40.5→41、
// 0.4→0），随机性变化完全不可见；超界值再经 int() 溢出成负数
// （1e30→-9223372036854775808），把合法形状的错误变成损坏的值。
func parseGeminiIntLike(raw json.RawMessage) (*int, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil, nil
	}
	var f float64
	if err := json.Unmarshal(trimmed, &f); err != nil {
		return nil, err
	}
	if f != math.Trunc(f) {
		return nil, fmt.Errorf("invalid value for int32 field topK: %s", trimmed)
	}
	if f < math.MinInt32 || f > math.MaxInt32 {
		return nil, fmt.Errorf("value out of range for int32 field topK: %s", trimmed)
	}
	n := int(f)
	return &n, nil
}

// wireThinkinCfg 的 IncludeThoughts 必须显式为真才能收到推理内容，
// 默认不返回。ThinkingBudget 用 token 数，与 Anthropic 的预算同量纲。
type wireThinkinCfg struct {
	IncludeThoughts bool   `json:"includeThoughts,omitempty"`
	ThinkingBudget  *int   `json:"thinkingBudget,omitempty"`
	ThinkingLevel   string `json:"thinkingLevel,omitempty"`
}

// UnmarshalJSON 同时接受 camelCase 与 snake_case：官方 protobuf/protojson 两种键名
// 都合法，且 google-genai Python SDK 的 ThinkingConfig 模型实测序列化出
// thinking_budget / include_thoughts 蛇形键（v3.12.0 抓包证实）。
func (c *wireThinkinCfg) UnmarshalJSON(data []byte) error {
	type plain wireThinkinCfg
	var aux struct {
		plain
		IncludeThoughtsSnake *bool  `json:"include_thoughts"`
		ThinkingBudgetSnake  *int   `json:"thinking_budget"`
		ThinkingLevelSnake   string `json:"thinking_level"`
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	*c = wireThinkinCfg(aux.plain)
	if c.ThinkingBudget == nil && aux.ThinkingBudgetSnake != nil {
		c.ThinkingBudget = aux.ThinkingBudgetSnake
	}
	if !c.IncludeThoughts && aux.IncludeThoughtsSnake != nil {
		c.IncludeThoughts = *aux.IncludeThoughtsSnake
	}
	if c.ThinkingLevel == "" && aux.ThinkingLevelSnake != "" {
		c.ThinkingLevel = aux.ThinkingLevelSnake
	}
	return nil
}

// wireResponse 既是非流式响应体，也是流式的每一帧：
// alt=sse 下每帧都是一个完整的 GenerateContentResponse。
type wireResponse struct {
	Candidates     []wireCandidate `json:"candidates,omitempty"`
	UsageMetadata  *wireUsage      `json:"usageMetadata,omitempty"`
	ModelVersion   string          `json:"modelVersion,omitempty"`
	ResponseID     string          `json:"responseId,omitempty"`
	PromptFeedback *wireFeedback   `json:"promptFeedback,omitempty"`
	Error          *wireError      `json:"error,omitempty"`
}

// UnmarshalJSON 兼容 protojson 双名：retryDelay/retry_delay、fieldViolations/field_violations，
// camelCase 非 null 优先；出站 Marshal 仍只写 camelCase tag。
func (d *wireErrorDetail) UnmarshalJSON(data []byte) error {
	type alias wireErrorDetail
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*d = wireErrorDetail(a)
	if err := applyProtoJSONKey(raw, "retryDelay", "retry_delay", &d.RetryDelay); err != nil {
		return err
	}
	return applyProtoJSONKey(raw, "fieldViolations", "field_violations", &d.FieldViolations)
}

// protoJSONRawKey 按 protojson 双名规则取值：camelCase 存在且非 null 时优先，
// 否则回落 proto snake_case（显式 0 视为已设置，不被 snake_case 覆盖）。
func protoJSONRawKey(m map[string]json.RawMessage, camel, snake string) (json.RawMessage, bool) {
	if v, ok := m[camel]; ok && string(v) != "null" {
		return v, true
	}
	if v, ok := m[snake]; ok && string(v) != "null" {
		return v, true
	}
	return nil, false
}

// applyProtoJSONKey 在 protojson 双名（camelCase 非 null 优先、snake_case 兜底）下
// 把命中的原始值解进 dst；两键皆缺席或为 null 时不改动 dst。
func applyProtoJSONKey[T any](raw map[string]json.RawMessage, camel, snake string, dst *T) error {
	v, ok := protoJSONRawKey(raw, camel, snake)
	if !ok {
		return nil
	}
	var tmp T
	if err := json.Unmarshal(v, &tmp); err != nil {
		return err
	}
	*dst = tmp
	return nil
}

// UnmarshalJSON 支持响应侧 protojson snake_case 别名，camelCase 优先；
// 出站 Marshal 仍只写 camelCase tag。
func (r *wireResponse) UnmarshalJSON(data []byte) error {
	type plain wireResponse
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if err := applyProtoJSONKey(raw, "usageMetadata", "usage_metadata", &p.UsageMetadata); err != nil {
		return err
	}
	if err := applyProtoJSONKey(raw, "modelVersion", "model_version", &p.ModelVersion); err != nil {
		return err
	}
	if err := applyProtoJSONKey(raw, "responseId", "response_id", &p.ResponseID); err != nil {
		return err
	}
	if err := applyProtoJSONKey(raw, "promptFeedback", "prompt_feedback", &p.PromptFeedback); err != nil {
		return err
	}
	*r = wireResponse(p)
	return nil
}

// UnmarshalJSON 支持 Candidate 的 protojson snake_case 别名（finish_reason 等）。
func (c *wireCandidate) UnmarshalJSON(data []byte) error {
	type plain wireCandidate
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if err := applyProtoJSONKey(raw, "finishReason", "finish_reason", &p.FinishReason); err != nil {
		return err
	}
	if err := applyProtoJSONKey(raw, "finishMessage", "finish_message", &p.FinishMessage); err != nil {
		return err
	}
	if err := applyProtoJSONKey(raw, "safetyRatings", "safety_ratings", &p.SafetyRatings); err != nil {
		return err
	}
	if err := applyProtoJSONKey(raw, "avgLogprobs", "avg_logprobs", &p.AvgLogprobs); err != nil {
		return err
	}
	// logprobsResult 与 avgLogprobs 同为候选级 Output-only 概率回执，protojson
	// 蛇形别名 logprobs_result 同样收下（camel 优先、snake 兜底）：此前只建模
	// camelCase 键，全蛇形响应里该键被静默吞掉、LogprobsResult 恒 nil，连
	// LogProbsDropNote 都不报，与同候选 finish_reason/safety_ratings/avg_logprobs
	// 都已归一蛇形别名的纪律不对称。内层蛇形载荷判据见 hasGeminiLogProbsPayload。
	if err := applyProtoJSONKey(raw, "logprobsResult", "logprobs_result", &p.LogprobsResult); err != nil {
		return err
	}
	// citationMetadata 与 finish_reason / safety_ratings / avg_logprobs /
	// logprobs_result 同为候选级回执，protojson 蛇形别名 citation_metadata 同样
	// 收下（camel 优先、snake 兜底）：此前只建模 camelCase 键，全蛇形响应里该键
	// 被 json.Unmarshal 静默吞掉、CitationMetadata 恒 nil，整批引用来源（URI/标题）
	// 连同 license/publicationDate 两条注记维一起无声丢失，与同候选兄弟键都已
	// 归一蛇形别名的纪律不对称。内层 citation_sources / citations 双名见
	// wireCitationMetadata.UnmarshalJSON。
	if err := applyProtoJSONKey(raw, "citationMetadata", "citation_metadata", &p.CitationMetadata); err != nil {
		return err
	}
	// groundingMetadata 与 citation_metadata 同为候选级接地回执，protojson 蛇形
	// 别名 grounding_metadata 同样收下（camel 优先、snake 兜底）：此前只建模
	// camelCase 键，官方 SDK model_dump() 的全蛇形响应（以及 convert_to_dict 的
	// 顶层 camel/嵌套 snake 混合形态里嵌套 grounding_metadata）里该键被
	// json.Unmarshal 静默吞掉、GroundingMetadata 恒 nil，整批接地来源
	// （web/retrievedContext/maps 的 URI/标题）连同 searchEntryPoint/webSearchQueries/
	// retrievalMetadata/confidenceScores/renderedParts 各注记维一起无声丢失，与同
	// 候选 finish_reason/safety_ratings/avg_logprobs/logprobs_result/citation_metadata
	// 都已归一蛇形别名的纪律不对称。内层 grounding_chunks/grounding_supports 双名见
	// wireGroundingMetadata.UnmarshalJSON。
	if err := applyProtoJSONKey(raw, "groundingMetadata", "grounding_metadata", &p.GroundingMetadata); err != nil {
		return err
	}
	// urlContextMetadata 与 grounding_metadata 同为候选级检索回执，protojson 蛇形
	// 别名 url_context_metadata 同样收下（camel 优先、snake 兜底）：此前只建模
	// camelCase 键，全蛇形/混合形态响应里该键被静默吞掉、UrlContextMetadata 恒 nil，
	// url_context 工具检索到的来源 URL 整批蒸发（既不进 ir.Citation，也无任何注记），
	// 与同候选兄弟键都已归一蛇形别名的纪律不对称。内层 url_metadata 及
	// retrieved_url/url_retrieval_status 双名见 wireUrlContextMetadata /
	// wireUrlMetadata 的 UnmarshalJSON；采集与状态归一仍走 candidateCitationsWithParts。
	if err := applyProtoJSONKey(raw, "urlContextMetadata", "url_context_metadata", &p.UrlContextMetadata); err != nil {
		return err
	}
	// continuationToken 与 finish_message / safety_ratings 同为候选级回执，protojson
	// 蛇形别名 continuation_token 同样收下（camel 优先、snake 兜底）：此前只建模
	// camelCase 键，全蛇形响应里该键被 json.Unmarshal 静默吞掉、ContinuationToken 恒空，
	// 续跑令牌无声丢失，与同候选兄弟键都已归一蛇形别名的纪律不对称。
	if err := applyProtoJSONKey(raw, "continuationToken", "continuation_token", &p.ContinuationToken); err != nil {
		return err
	}
	*c = wireCandidate(p)
	return nil
}

type wireCandidate struct {
	Content      *wireContent `json:"content,omitempty"`
	FinishReason string       `json:"finishReason,omitempty"`
	Index        int          `json:"index,omitempty"`
	// FinishMessage 是上游随 finishReason 附的人类可读原因（比如具体
	// 触发了哪条安全策略）。IR 的 StopReason 是五个枚举之一，装不下它，
	// 所以只报说明、不改枚举——枚举已由 finishReason 决定，拿这里的
	// 文本去改会让两个来源打架。
	FinishMessage string `json:"finishMessage,omitempty"`
	// CitationMetadata / GroundingMetadata 是 gemini 的来源标注：开了 Google
	// Search grounding（或代码引用）的上游会在候选上带出引用来源。此前二者都
	// 没建模→json.Unmarshal 静默吞掉，IR 的 Citation 槽位（chat 的 annotations、
	// anthropic 的 citations 都填它）在 gemini 上游这一路恒空、且无任何注记，
	// 与 wirePart 显式收未知键并报出的自我纪律相矛盾。只抽带 URI 的条目映进
	// ir.Citation（Portable 以 URL 为身份）；字节偏移的取舍见 candidateCitations。
	CitationMetadata  *wireCitationMetadata  `json:"citationMetadata,omitempty"`
	GroundingMetadata *wireGroundingMetadata `json:"groundingMetadata,omitempty"`
	// LogprobsResult 是上游按 responseLogprobs=true 计算出的逐 token 对数概率
	// （官方 Candidate.logprobsResult，Output only）。IR 响应模型没有逐 token
	// 概率槽位，只探测**真载荷**并计数报出——与 chat/responses 解码器同款载荷
	// 感知处置（LogProbsDropNote）。判据见 hasGeminiLogProbsPayload：logprobsResult
	// 是对象（topCandidates/chosenCandidates 数组 + logProbabilitySum 标量），空壳
	// 对象不算丢弃、不计数，避免朴素存在性判据的假阳性。不建模内部结构：只需知道
	// 「有没有真载荷」，不需解析内容。
	LogprobsResult json.RawMessage `json:"logprobsResult,omitempty"`
	// AvgLogprobs 是上游按 responseLogprobs=true 算出的候选平均对数概率
	// （官方 Candidate.avgLogprobs，Output only，float）。它与 logprobsResult
	// 是两条独立回执：上游可以只回标量均值而不带逐 token 明细（或明细为空壳）。
	// 此前未建模→json.Unmarshal 静默吞掉，候选只带 avgLogprobs 时连
	// LogProbsDropNote 都不报，与同候选上 logprobsResult/safetyRatings 都已
	// 建模报出的纪律不一致。指针：0 是合法均值（概率 1），omitempty 区分不了
	// 「没给」与「给了 0」，非 nil 即真载荷。IR 无槽位，只探测计数报出。
	AvgLogprobs *float64 `json:"avgLogprobs,omitempty"`
	// UrlContextMetadata 是 url_context 工具的检索确认（Output only）：上游
	// 成功取回的 URL 是来源归属（与 groundingChunks.web 同维），此前未建模→
	// json.Unmarshal 静默吞掉，与 Round 33 对 citationMetadata/groundingMetadata
	// 的保全纪律不一致。只采 SUCCESS/UNSPECIFIED 状态的 retrievedUrl 映进
	// ir.Citation；非成功状态（ERROR/PAYWALL/UNSAFE）的 URL 模型没用到，不是引用。
	UrlContextMetadata *wireUrlContextMetadata `json:"urlContextMetadata,omitempty"`
	// SafetyRatings 是上游对候选的按类别内容安全评级（官方 Candidate.safetyRatings，
	// Output only，「List of ratings for the safety of a response candidate」）。
	// 此前未建模→json.Unmarshal 静默吞掉，与同为 Output only 的 logprobsResult /
	// citationMetadata / groundingMetadata / urlContextMetadata 都已建模并报出的
	// 纪律不一致。IR 响应模型没有结构化安全评级槽位（gemini 形状与 chat/responses
	// 的 moderation 回执不同构，硬塞会让客户端误解析），故只探测计数经
	// SafetyRatingsDropNote 报出——含 finishReason=SAFETY 被拦时的类别/概率/拦截
	// 明细，也含正常完成时的信息性评级。
	SafetyRatings []wireSafetyRating `json:"safetyRatings,omitempty"`
	// ContinuationToken 是上游随 finishReason=CONTINUATION（或流式中途检查点
	// finishReason 缺席）返回的不透明续跑令牌（官方 Candidate.continuationToken，
	// Output only，opaque bytes，wire 上是 base64 串）。客户端把它放进后续
	// GenerateContentRequest.continuationToken 才能接着生成（google-genai
	// _extra_utils.should_continue_generation / can_resume_stream 据此自动续跑）。
	// IR 响应模型没有续跑令牌槽位（convertFinishReason 注释在案），此前未建模→
	// json.Unmarshal 静默吞掉，连注记都不报，与同候选 finishMessage/safetyRatings/
	// logprobsResult 都已建模报出的纪律不一致。只探测真载荷（非空串）计数经
	// ContinuationTokenDropNote 报出，内容不进 IR。空串/null 空壳不算载荷（规则 a）。
	ContinuationToken string `json:"continuationToken,omitempty"`
}

// wireSafetyRating 是单条按类别的内容安全评级（官方 Candidate.safetyRatings[]
// 的元素，v1beta SafetyRating：category 危害类别 / probability 命中概率档 /
// blocked 是否因此拦截）。只用于探测存在性并计数，字段内容不进 IR。
type wireSafetyRating struct {
	Category    string `json:"category,omitempty"`
	Probability string `json:"probability,omitempty"`
	Blocked     bool   `json:"blocked,omitempty"`
}

// wireCitationMetadata 是候选级引用集合（官方 CitationMetadata.citationSources）。
type wireCitationMetadata struct {
	CitationSources []wireCitationSource `json:"citationSources,omitempty"`
}

// UnmarshalJSON 兼容引用集合的三种规范键名，camelCase 优先：
//   - citationSources：REST/protojson 默认 camelCase 形（官方 REST 响应即此）；
//   - citation_sources：protojson 允许的 proto 原始蛇形字段名；
//   - citations：官方 google-genai Python SDK（3.12.0 types.py CitationMetadata）
//     把该字段改名为 citations（_rename_citation_sources 校验器只把入站
//     citationSources 归一到 citations），model_dump 重序列化即发此键。
//
// 此前只认 citationSources：全蛇形或 SDK 重序列化形态里整个引用集合被
// json.Unmarshal 静默吞掉，candidateCitations 拿到空集，来源标注连同
// license/publicationDate 注记维一起无声丢失。只影响反序列化，出站 Marshal
// 仍按 camelCase tag 归一。
func (m *wireCitationMetadata) UnmarshalJSON(data []byte) error {
	type plain wireCitationMetadata
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if err := applyProtoJSONKey(raw, "citationSources", "citation_sources", &p.CitationSources); err != nil {
		return err
	}
	if p.CitationSources == nil {
		if v, ok := raw["citations"]; ok && string(v) != "null" {
			var cs []wireCitationSource
			if err := json.Unmarshal(v, &cs); err != nil {
				return err
			}
			p.CitationSources = cs
		}
	}
	*m = wireCitationMetadata(p)
	return nil
}

// wireCitationSource 单条引用来源（官方 CitationSource：uri/startIndex/endIndex/
// license/publicationDate）。只 URI 进 IR；startIndex/endIndex 是相对候选全文的**字节**偏移，
// 与 IR 的 rune 口径不符，换算不可靠，故不携带（见 candidateCitations）。license
// 是来源的版权/许可标识，ir.Citation 无对应槽位、gemini 入站与出站双向支持（license 等维度仍未映射），
// 故探测计数经 CitationLicenseDropNote 报出（countCitationLicenses），不静默丢弃。
// publicationDate 是来源的出版日期（官方 GoogleTypeDate {year,month,day}，Output only），
// 与 license 同维：ir.Citation 没有承载出版日期的槽位，此前未建模→json.Unmarshal
// 静默吞掉、流式与非流式都不报，故探测真载荷计数经 CitationPublicationDateDropNote
// 报出（countCitationPublicationDates）；空壳 {} 不算载荷（与 license 空串不计同规）。
type wireCitationSource struct {
	URI        string `json:"uri,omitempty"`
	Title      string `json:"title,omitempty"`
	StartIndex int    `json:"startIndex,omitempty"`
	EndIndex   int    `json:"endIndex,omitempty"`
	License    string `json:"license,omitempty"`
	// PublicationDate 指针区分「没给」（nil）与「给了空壳 {}」（非 nil 全零）：
	// 后者不算真载荷，避免朴素存在性判据的假阳性（规则 a）。
	PublicationDate *wirePublicationDate `json:"publicationDate,omitempty"`
}

// UnmarshalJSON 兼容出版日期的 protojson 蛇形别名 publication_date（官方
// google-genai types.py Citation.publication_date，model_dump 重序列化即发此键），
// camelCase publicationDate 优先。此前只认 camelCase：全蛇形引用来源里出版日期
// 被静默吞掉，CitationPublicationDateDropNote 恒不报——该维在 camel 形态已建模
// 报出，蛇形形态却无声丢失，判据不对称。uri/title/license 是单词键，两种命名
// 同形，无需别名；startIndex/endIndex 不进 IR（字节偏移取舍见 candidateCitations），
// 不随本次归一。只影响反序列化，出站 Marshal 仍按 camelCase tag。
func (s *wireCitationSource) UnmarshalJSON(data []byte) error {
	type plain wireCitationSource
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if err := applyProtoJSONKey(raw, "publicationDate", "publication_date", &p.PublicationDate); err != nil {
		return err
	}
	*s = wireCitationSource(p)
	return nil
}

// wirePublicationDate 是引用来源的出版日期（官方 GoogleTypeDate：year/month/day，
// 皆可选）。任一分量非零即真载荷（year-only 的部分日期也算）；全零（空壳 {}）
// 或缺席不算。
type wirePublicationDate struct {
	Year  int `json:"year,omitempty"`
	Month int `json:"month,omitempty"`
	Day   int `json:"day,omitempty"`
}

// wireGroundingMetadata 是检索接地元数据。取 groundingChunks 里带 URI 的
// 来源（web / retrievedContext / maps），并用 groundingSupports 的 segment.text
// 补 CitedText、groundingChunkIndices 过滤未被引用的 web 块（不把字节偏移
// 写入 Start/End）；searchEntryPoint、webSearchQueries 无 IR 槽位，不进引用，
// 但探测真载荷后经 GroundingSearchDropNote 计数报出，不静默丢弃（见下）。
type wireGroundingMetadata struct {
	GroundingChunks   []wireGroundingChunk   `json:"groundingChunks,omitempty"`
	GroundingSupports []wireGroundingSupport `json:"groundingSupports,omitempty"`
	// SearchEntryPoint / WebSearchQueries 是 Google Search 接地的检索回执
	// （官方 GroundingMetadata.searchEntryPoint / webSearchQueries，Output only）：
	// 前者是上游渲染好的搜索入口 HTML（renderedContent/sdkBlob），后者是模型实际
	// 跑过的检索查询串。二者都没有 IR 槽位（chat/responses/anthropic 的响应模型
	// 装不下搜索查询列表与搜索 widget HTML），此前未建模→json.Unmarshal 静默吞掉，
	// 与同结构里 groundingChunks/groundingSupports 都已采集、urlContextMetadata
	// 已建模报出的纪律不一致。故只探测真载荷并计数经 GroundingSearchDropNote 报出
	// （与 SafetyRatingsDropNote / LogProbsDropNote 同款「上游给了、IR 无槽位」处置）。
	SearchEntryPoint *wireSearchEntryPoint `json:"searchEntryPoint,omitempty"`
	WebSearchQueries []string              `json:"webSearchQueries,omitempty"`
	// RetrievalMetadata 是检索接地源的元数据（官方 google-genai
	// GroundingMetadata.retrieval_metadata，Output only）：其
	// googleSearchDynamicRetrievalScore 是「一次 Google Search 查询能否帮助回答」
	// 的动态检索置信分（[0,1]，仅在开启 Google Search grounding + dynamic retrieval
	// 时填充，用来决定是否触发搜索）。IR 响应模型没有承载检索置信分的槽位
	// （chat/responses/anthropic 的响应都装不下），此前未建模→json.Unmarshal 静默
	// 吞掉，与同结构里 searchEntryPoint/webSearchQueries 都已探测报出的纪律不一致。
	// 故只探测真载荷并计数经 GroundingRetrievalDropNote 报出（与 GroundingSearchDropNote
	// 同款「上游给了、IR 无槽位」处置）；与那条分账：查询串/搜索入口 HTML 与动态检索
	// 置信分可独立到达，只给分值不带查询串时也要报。
	RetrievalMetadata *wireRetrievalMetadata `json:"retrievalMetadata,omitempty"`
}

// wireRetrievalMetadata 是官方 RetrievalMetadata：googleSearchDynamicRetrievalScore
// 是动态检索置信分（[0,1]）。指针：0 是合法分值（「搜索无帮助」），omitempty 区分
// 不了「没给」与「给了 0」，非 nil 即真载荷。只用于探测存在性，内容不进 IR。
type wireRetrievalMetadata struct {
	GoogleSearchDynamicRetrievalScore *float64 `json:"googleSearchDynamicRetrievalScore,omitempty"`
}

// wireSearchEntryPoint 是官方 SearchEntryPoint：renderedContent 是可直接嵌入的
// 搜索入口 HTML，sdkBlob 是供 SDK 渲染的不透明 blob。只用于探测存在性，内容不进 IR。
type wireSearchEntryPoint struct {
	RenderedContent string `json:"renderedContent,omitempty"`
	SdkBlob         string `json:"sdkBlob,omitempty"`
}

// UnmarshalJSON 兼容 protojson 的 snake_case 键（search_entry_point /
// web_search_queries / grounding_chunks / grounding_supports），camelCase 优先。
// groundingChunks/groundingSupports 此前只按 camel tag 解码：官方 SDK model_dump()
// 的全蛇形（及 convert_to_dict 嵌套 snake）形态里这两个键被静默吞掉，接地来源块
// 与分段支撑整批蒸发——外层 grounding_metadata 别名归一后，内层这两键也须同口径
// 收下，否则蛇形载荷仍进不来。出站 Marshal 仍只写 camelCase。
func (g *wireGroundingMetadata) UnmarshalJSON(data []byte) error {
	type plain wireGroundingMetadata
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if err := applyProtoJSONKey(raw, "groundingChunks", "grounding_chunks", &p.GroundingChunks); err != nil {
		return err
	}
	if err := applyProtoJSONKey(raw, "groundingSupports", "grounding_supports", &p.GroundingSupports); err != nil {
		return err
	}
	if err := applyProtoJSONKey(raw, "searchEntryPoint", "search_entry_point", &p.SearchEntryPoint); err != nil {
		return err
	}
	if err := applyProtoJSONKey(raw, "webSearchQueries", "web_search_queries", &p.WebSearchQueries); err != nil {
		return err
	}
	if err := applyProtoJSONKey(raw, "retrievalMetadata", "retrieval_metadata", &p.RetrievalMetadata); err != nil {
		return err
	}
	*g = wireGroundingMetadata(p)
	return nil
}

// UnmarshalJSON 兼容 SearchEntryPoint 内层 snake_case 键（rendered_content / sdk_blob）。
func (s *wireSearchEntryPoint) UnmarshalJSON(data []byte) error {
	type plain wireSearchEntryPoint
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if err := applyProtoJSONKey(raw, "renderedContent", "rendered_content", &p.RenderedContent); err != nil {
		return err
	}
	if err := applyProtoJSONKey(raw, "sdkBlob", "sdk_blob", &p.SdkBlob); err != nil {
		return err
	}
	*s = wireSearchEntryPoint(p)
	return nil
}

// UnmarshalJSON 兼容 RetrievalMetadata 内层 snake_case 键
// （google_search_dynamic_retrieval_score），camelCase 优先。
func (r *wireRetrievalMetadata) UnmarshalJSON(data []byte) error {
	type plain wireRetrievalMetadata
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if err := applyProtoJSONKey(raw, "googleSearchDynamicRetrievalScore", "google_search_dynamic_retrieval_score", &p.GoogleSearchDynamicRetrievalScore); err != nil {
		return err
	}
	*r = wireRetrievalMetadata(p)
	return nil
}

type wireGroundingSupport struct {
	Segment               *wireGroundingSegment `json:"segment,omitempty"`
	GroundingChunkIndices []int                 `json:"groundingChunkIndices,omitempty"`
	// ConfidenceScores 是接地分段对各引用来源的逐源置信分（官方 google-genai
	// GroundingSupport.confidence_scores，Output only）：与 groundingChunkIndices
	// 等长一一对应，[0,1]，1 最置信。IR 响应模型没有承载逐源置信分的槽位
	// （chat/responses/anthropic 的响应都装不下），此前未建模→json.Unmarshal
	// 静默吞掉，与同结构里 segment.text/groundingChunkIndices 已采集进 ir.Citation、
	// searchEntryPoint/webSearchQueries/retrievalMetadata 都已探测报出的纪律不一致。
	// 故只探测真载荷并计数经 GroundingSupportConfidenceDropNote 报出（与
	// GroundingRetrievalDropNote 同款「上游给了、IR 无槽位」处置）；与那条分账：
	// 那条报「是否触发搜索」的动态检索置信分，这条报「各来源对分段支撑强度」的
	// 逐源置信分，二者可独立到达。只用于探测存在性，内容不进 IR。
	ConfidenceScores []float64 `json:"confidenceScores,omitempty"`
	// RenderedParts 是接地分段关联的渲染部件索引（官方 google-genai
	// GroundingSupport.rendered_parts，Output only）：指向 GroundingMetadata
	// 的 rendered_parts 列表，标明哪些渲染部件（如图表/图像）与这段接地文字
	// 关联。IR 响应模型没有承载渲染部件索引的槽位（chat/responses/anthropic
	// 的响应都装不下），此前未建模→json.Unmarshal 静默吞掉，与同结构里
	// segment.text/groundingChunkIndices 已采集进 ir.Citation、confidenceScores
	// 已探测报出的纪律不一致。故只探测真载荷并计数经
	// GroundingSupportRenderedPartsDropNote 报出（与 GroundingSupportConfidenceDropNote
	// 同款「上游给了、IR 无槽位」处置）；与那条分账：那条报「各来源对分段的
	// 支撑强度」逐源置信分，这条报「分段关联了哪些渲染部件」索引，二者可独立
	// 到达。只用于探测存在性，内容不进 IR。
	RenderedParts []int `json:"renderedParts,omitempty"`
}

// UnmarshalJSON 兼容 protojson 的 snake_case 键 confidence_scores /
// grounding_chunk_indices，camelCase 优先。groundingChunkIndices 此前只按 camel
// tag 解码：蛇形形态里该键被静默吞掉，分段→来源块的索引映射丢失，引用采集会
// 因找不到对应 chunk 而整段落空，故与 confidence_scores 同口径收下。
func (s *wireGroundingSupport) UnmarshalJSON(data []byte) error {
	type plain wireGroundingSupport
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if err := applyProtoJSONKey(raw, "groundingChunkIndices", "grounding_chunk_indices", &p.GroundingChunkIndices); err != nil {
		return err
	}
	if err := applyProtoJSONKey(raw, "confidenceScores", "confidence_scores", &p.ConfidenceScores); err != nil {
		return err
	}
	if err := applyProtoJSONKey(raw, "renderedParts", "rendered_parts", &p.RenderedParts); err != nil {
		return err
	}
	*s = wireGroundingSupport(p)
	return nil
}

type wireGroundingSegment struct {
	Text string `json:"text,omitempty"`
	// PartIndex 是官方 Segment.part_index：被引片段所属 Part 在 Content.parts
	// 内的下标（google-genai Segment.part_index 文档）。缺省 nil 与 part 0 区分。
	PartIndex *int `json:"partIndex,omitempty"`
}

// UnmarshalJSON 兼容 protojson 的 snake_case 键 part_index。
func (s *wireGroundingSegment) UnmarshalJSON(data []byte) error {
	type plain wireGroundingSegment
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if err := applyProtoJSONKey(raw, "partIndex", "part_index", &p.PartIndex); err != nil {
		return err
	}
	*s = wireGroundingSegment(p)
	return nil
}

// wireGroundingChunk 一个接地来源块。web 是网页检索结果，retrievedContext 是
// 文件检索工具的结果，maps 是 Google Maps 接地（grounding with Google Maps）
// 的地点结果，三者都带 URI（+标题）。maps 此前未建模→json.Unmarshal 静默吞掉，
// 地点来源的 URI/标题整段蒸发，与 web/retrievedContext 都已采集的纪律不一致。
type wireGroundingChunk struct {
	Web              *wireWebSource    `json:"web,omitempty"`
	RetrievedContext *wireRetrievedCtx `json:"retrievedContext,omitempty"`
	Maps             *wireMapsSource   `json:"maps,omitempty"`
}

// UnmarshalJSON 兼容 protojson 的 snake_case 键 retrieved_context，camelCase 优先。
// web/maps 是单词键无蛇形变体；retrievedContext 此前只按 camel tag 解码，蛇形形态
// 里文件检索来源块被静默吞掉，与外层 grounding_chunks 别名归一配套收下。
func (c *wireGroundingChunk) UnmarshalJSON(data []byte) error {
	type plain wireGroundingChunk
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if err := applyProtoJSONKey(raw, "retrievedContext", "retrieved_context", &p.RetrievedContext); err != nil {
		return err
	}
	*c = wireGroundingChunk(p)
	return nil
}

type wireWebSource struct {
	URI   string `json:"uri,omitempty"`
	Title string `json:"title,omitempty"`
}

// wireMapsSource 是 Google Maps 接地的地点来源（官方 GroundingChunk.maps：
// uri/title/place_id/text/...）。只 URI+标题进 ir.Citation（来源身份），
// place_id 等地点专属维 IR 无槽位、外族也表达不了，不携带。
type wireMapsSource struct {
	URI   string `json:"uri,omitempty"`
	Title string `json:"title,omitempty"`
}

type wireRetrievedCtx struct {
	URI   string `json:"uri,omitempty"`
	Title string `json:"title,omitempty"`
	Text  string `json:"text,omitempty"`
}

// wireUrlContextMetadata 是 url_context 工具的检索结果集合（官方
// UrlContextMetadata.urlMetadata[]）。只建模 retrievedUrl 与
// urlRetrievalStatus：前者是来源归属（映进 ir.Citation），后者门控
// 是否采集（非 SUCCESS 的 URL 模型没用到，不算引用）。
type wireUrlContextMetadata struct {
	UrlMetadata []wireUrlMetadata `json:"urlMetadata,omitempty"`
}

// UnmarshalJSON 兼容 protojson 的 snake_case 键 url_metadata，camelCase 优先。
// 此前只按 camel tag 解码：官方 SDK model_dump() 全蛇形（及 convert_to_dict 嵌套
// snake）形态里该键被静默吞掉，url_context 来源集合整批蒸发，与外层
// url_context_metadata 别名归一配套收下。出站 Marshal 仍只写 camelCase。
func (u *wireUrlContextMetadata) UnmarshalJSON(data []byte) error {
	type plain wireUrlContextMetadata
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if err := applyProtoJSONKey(raw, "urlMetadata", "url_metadata", &p.UrlMetadata); err != nil {
		return err
	}
	*u = wireUrlContextMetadata(p)
	return nil
}

type wireUrlMetadata struct {
	RetrievedUrl       string `json:"retrievedUrl,omitempty"`
	UrlRetrievalStatus string `json:"urlRetrievalStatus,omitempty"`
}

// UnmarshalJSON 兼容 protojson 的 snake_case 键 retrieved_url /
// url_retrieval_status，camelCase 优先。此前只按 camel tag 解码：蛇形形态里
// 来源 URL 与检索状态被静默吞掉，即便外层 url_metadata 收下，状态恒空也会被
// candidateCitationsWithParts 的 SUCCESS 门控挡在采集之外。状态值的
// URL_RETRIEVAL_STATUS_ 前缀归一仍由 candidateCitationsWithParts 既有逻辑处理，
// 本方法只做键名双名兼容，不改采集判据。
func (u *wireUrlMetadata) UnmarshalJSON(data []byte) error {
	type plain wireUrlMetadata
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if err := applyProtoJSONKey(raw, "retrievedUrl", "retrieved_url", &p.RetrievedUrl); err != nil {
		return err
	}
	if err := applyProtoJSONKey(raw, "urlRetrievalStatus", "url_retrieval_status", &p.UrlRetrievalStatus); err != nil {
		return err
	}
	*u = wireUrlMetadata(p)
	return nil
}

// wireFeedback 的 BlockReason 表示整个请求被安全策略拒了，
// 此时 candidates 为空，错误只能从这里读出。
type wireFeedback struct {
	BlockReason string `json:"blockReason,omitempty"`
	// SafetyRatings 是上游对 **prompt 本身**（而非输出候选）算出的按类别内容
	// 安全评级（官方 PromptFeedback.safetyRatings：「Ratings for safety of the
	// prompt. There is at most one rating per category.」）。与 Candidate.safetyRatings
	// 同维（都是 wireSafetyRating 形状）但异源：那一条评的是模型输出、这一条评的是
	// 用户输入。此前未建模→promptFeedback 只读了 blockReason，整段 prompt 级评级被
	// json.Unmarshal 静默吞掉：prompt 被安全拦截时（candidates 为空）客户端只拿到一个
	// blockReason 枚举，看不到具体命中哪些危害类别、概率多强、是否因此拦截。IR 无结构
	// 化安全评级槽位（同 Candidate.safetyRatings 的取舍），故只探测计数，经 Notes()/
	// DecodeResponseLossy 用 **prompt 专属措辞** 报出（PromptSafetyRatingsDropNote），
	// 与候选级分账——共用候选措辞会把「评的是 prompt」误说成「评的是 candidate」。
	// 官方 blockReasonMessage 字段不在 v1beta discovery 文档里（未证实存在），不建模。
	SafetyRatings []wireSafetyRating `json:"safetyRatings,omitempty"`
}

// UnmarshalJSON 支持 PromptFeedback 的 protojson snake_case 别名（block_reason 等）。
func (f *wireFeedback) UnmarshalJSON(data []byte) error {
	type plain wireFeedback
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if err := applyProtoJSONKey(raw, "blockReason", "block_reason", &p.BlockReason); err != nil {
		return err
	}
	if err := applyProtoJSONKey(raw, "safetyRatings", "safety_ratings", &p.SafetyRatings); err != nil {
		return err
	}
	*f = wireFeedback(p)
	return nil
}

type wireUsage struct {
	PromptTokenCount     int64 `json:"promptTokenCount,omitempty"`
	CandidatesTokenCount int64 `json:"candidatesTokenCount,omitempty"`
	CachedContentTokens  int64 `json:"cachedContentTokenCount,omitempty"`
	// ThoughtsTokenCount 是推理消耗，不含在 CandidatesTokenCount 里，
	// 计费上属于输出，累加进 output 才与账单一致。
	ThoughtsTokenCount int64 `json:"thoughtsTokenCount,omitempty"`
	// ToolUsePromptTokenCount 是生成函数调用参数的消耗。名字里带 Prompt 是
	// 上游的历史命名，语义上属于输出侧：它与 ThoughtsTokenCount 一样不含在
	// CandidatesTokenCount 里，而是 totalTokenCount 的一个独立加项。此前这一维
	// 全仓无人接收，工具调用回合的输出被系统性少计（少计的正是最贵的那部分）。
	ToolUsePromptTokenCount int64 `json:"toolUsePromptTokenCount,omitempty"`
	TotalTokenCount         int64 `json:"totalTokenCount,omitempty"`
	// ServiceTier 是上游回显的实际执行档位（Output only，enum
	// unspecified/standard/flex/priority）。此前未建模→gemini 上游时档位回声被
	// json.Unmarshal 静默吞掉，IR.Response.ServiceTier 恒空：客户端拿不到实际
	// 计费/优先级档位、也没有任何注记，与 anthropic/chat/responses 三族都捕获
	// tier echo 不对称。归一与透传见 decode_stream.go normalizeServiceTier。
	ServiceTier string `json:"serviceTier,omitempty"`
	// TrafficType 是 Vertex/Gemini usageMetadata 的实际流量类型回显
	//（ON_DEMAND/ON_DEMAND_PRIORITY/ON_DEMAND_FLEX 等），与 serviceTier
	// 一样能标识执行档位；Bifrost 优先读 trafficType 再回落 serviceTier。
	TrafficType string `json:"trafficType,omitempty"`
	// 以下五个 *TokensDetails 是官方 UsageMetadata 按模态（TEXT/IMAGE/AUDIO/
	// VIDEO）拆分的 token 明细，元素为 ModalityTokenCount{modality,tokenCount}。
	// 此前全未建模→多模态 gemini 上游返回时被 json.Unmarshal 静默吞掉，与已保全
	// 的 chat prompt_tokens_details.image_tokens/text_tokens（轮次41）同一类缺口。
	// 能归一进 IR 既有模态槽位的（输入 TEXT/IMAGE/AUDIO、输出 TEXT/AUDIO）保全；
	// IR 无槽位的（VIDEO 两侧、输出侧 IMAGE、缓存与工具用量的模态细分）计数后经
	// 注记报出，不静默丢弃。Gemini API 用 responseTokensDetails、Vertex 用
	// candidatesTokensDetails 指同一份输出明细，两者都收。
	PromptTokensDetails        []wireModalityTokenCount `json:"promptTokensDetails,omitempty"`
	CandidatesTokensDetails    []wireModalityTokenCount `json:"candidatesTokensDetails,omitempty"`
	ResponseTokensDetails      []wireModalityTokenCount `json:"responseTokensDetails,omitempty"`
	CacheTokensDetails         []wireModalityTokenCount `json:"cacheTokensDetails,omitempty"`
	ToolUsePromptTokensDetails []wireModalityTokenCount `json:"toolUsePromptTokensDetails,omitempty"`
}

// wireModalityTokenCount 是官方 ModalityTokenCount：一种模态消耗了多少 token。
// modality 取值 TEXT/IMAGE/AUDIO/VIDEO（及 MODALITY_UNSPECIFIED）。
type wireModalityTokenCount struct {
	Modality   string `json:"modality,omitempty"`
	TokenCount int64  `json:"tokenCount,omitempty"`
}

// UnmarshalJSON 兼容 ModalityTokenCount.tokenCount / token_count 双名。
func (m *wireModalityTokenCount) UnmarshalJSON(data []byte) error {
	type plain wireModalityTokenCount
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if v, ok := protoJSONRawKey(raw, "tokenCount", "token_count"); ok {
		if err := json.Unmarshal(v, &p.TokenCount); err != nil {
			return err
		}
	}
	*m = wireModalityTokenCount(p)
	return nil
}

// UnmarshalJSON 兼容 UsageMetadata 全部计数字段、档位与模态明细的 proto snake_case
// 名（protojson 规范允许 lowerCamelCase 与原始 snake_case），camelCase 非 null 优先。
// 只改反序列化，不改变出站 camelCase 编码字节。
func (w *wireUsage) UnmarshalJSON(data []byte) error {
	type plain wireUsage
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	for _, item := range []struct {
		camel, snake string
		dst          any
	}{
		{"promptTokenCount", "prompt_token_count", &p.PromptTokenCount},
		{"candidatesTokenCount", "candidates_token_count", &p.CandidatesTokenCount},
		{"cachedContentTokenCount", "cached_content_token_count", &p.CachedContentTokens},
		{"thoughtsTokenCount", "thoughts_token_count", &p.ThoughtsTokenCount},
		{"toolUsePromptTokenCount", "tool_use_prompt_token_count", &p.ToolUsePromptTokenCount},
		{"totalTokenCount", "total_token_count", &p.TotalTokenCount},
		{"serviceTier", "service_tier", &p.ServiceTier},
		{"trafficType", "traffic_type", &p.TrafficType},
		{"promptTokensDetails", "prompt_tokens_details", &p.PromptTokensDetails},
		{"candidatesTokensDetails", "candidates_tokens_details", &p.CandidatesTokensDetails},
		{"responseTokensDetails", "response_tokens_details", &p.ResponseTokensDetails},
		{"cacheTokensDetails", "cache_tokens_details", &p.CacheTokensDetails},
		{"toolUsePromptTokensDetails", "tool_use_prompt_tokens_details", &p.ToolUsePromptTokensDetails},
	} {
		if v, ok := protoJSONRawKey(raw, item.camel, item.snake); ok {
			if err := json.Unmarshal(v, item.dst); err != nil {
				return err
			}
		}
	}
	*w = wireUsage(p)
	return nil
}

type wireError struct {
	Code    int    `json:"code,omitempty"`
	Message string `json:"message"`
	Status  string `json:"status,omitempty"`
	// Details 是 google.rpc 的错误明细数组，按 @type 区分成员类型。
	// 唯一被采信的是 RetryInfo——它是本协议里唯一结构化的到期信息。
	Details []wireErrorDetail `json:"details,omitempty"`
	// CodeStr 保存上游给的是非数值字符串 code（如 "rate_limit_exceeded"）时的原码。
	// 入站宽容（官方 google-genai SDK 不强转 code 类型），出站仍只写数值 Code。
	CodeStr string `json:"-"`
}

// UnmarshalJSON 容忍 OpenAI 兼容网关/代理把 code 写成字符串（"429" 或
// "rate_limit_exceeded"）的错误信封；保持 Code 字段为 int 以免破坏包内构造点。
// 对象/数组等真畸形 code 仍返回反序列化错误，交由坏帧分类处理。
func (e *wireError) UnmarshalJSON(data []byte) error {
	type alias wireError
	var aux struct {
		*alias
		Code json.RawMessage `json:"code"`
	}
	a := alias(*e)
	aux.alias = &a
	uerr := json.Unmarshal(data, &aux)
	// 与 encoding/json 原生部分填充语义一致：即使 message 等字段类型不符，
	// 也要保留已解出的 status/code 并返回该类型错误（DecodeError 依赖此 salvage）。
	*e = wireError(a)
	e.Code, e.CodeStr = 0, ""
	var cerr error
	raw := strings.TrimSpace(string(aux.Code))
	switch {
	case raw == "" || raw == "null":
	case strings.HasPrefix(raw, `"`):
		var s string
		if err := json.Unmarshal(aux.Code, &s); err != nil {
			cerr = err
		} else {
			e.CodeStr = s
			if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
				e.Code = n
			}
		}
	default:
		cerr = json.Unmarshal(aux.Code, &e.Code)
	}
	if uerr != nil {
		return uerr
	}
	return cerr
}

// wireErrorDetail 只解出 RetryInfo 需要的两个键。
//
// 不解 ErrorInfo.reason（RATE_LIMIT_EXCEEDED vs MODEL_CAPACITY_EXHAUSTED）：
// 两者对本服务的处置相同——都是换目标 + 按到期时刻冷却，分开只会多一条
// 没有行为差异的分支。
type wireErrorDetail struct {
	Type string `json:"@type,omitempty"`
	// RetryDelay 是 google.protobuf.Duration 的 JSON 串（秒数加 s 后缀），形如 "0.201506475s" 或 "90s"。
	RetryDelay string `json:"retryDelay,omitempty"`
	// FieldViolations 是 google.rpc.BadRequest 的字段级违规列表。
	FieldViolations []wireFieldViolation `json:"fieldViolations,omitempty"`
}

// retryInfoType 是 google.rpc.RetryInfo 的完整类型 URL。
//
// 全串比对而不是后缀匹配：details 数组里还有 ErrorInfo、QuotaFailure、
// BadRequest 等成员，宽松匹配会把别人的字段读成到期时刻。
const retryInfoType = "type.googleapis.com/google.rpc.RetryInfo"

// badRequestDetailType 是 google.rpc.BadRequest 的完整类型 URL。
const badRequestDetailType = "type.googleapis.com/google.rpc.BadRequest"

type wireErrorEnvelope struct {
	Error wireError `json:"error"`
}

// 角色名。本协议用 model 而非 assistant。
const (
	roleUser  = "user"
	roleModel = "model"
)

// 函数调用模式，大写是协议要求。
const (
	modeAuto = "AUTO"
	modeAny  = "ANY"
	modeNone = "NONE"
)
