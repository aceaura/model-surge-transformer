// Package transformer 是 model-surge-transformer 的稳定公共门面。
//
// 内核语义以 docs/model-surge-transformer-design.md 为准：Canonical IR 为
// 唯一交汇点；每次 Attempt 从原始 IR 深克隆后按目标协议编码；转换内核不
// 拥有调度、凭据、重试与 committed 决策。
package transformer

import (
	"encoding/json"
	"fmt"

	"github.com/aceaura/model-surge-transformer/backend/bridge"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
	"github.com/aceaura/model-surge-transformer/backend/wireparam"
)

// Target 是转换需要的窄目标结构：协议、native model 与参数策略。
// 不含 Relay 的评分、权重、冷却或数据库 ID（设计文档 §12.2）。
type Target struct {
	Protocol    string          `json:"protocol"`
	NativeModel string          `json:"native_model"`
	Defaults    json.RawMessage `json:"defaults,omitempty"`
	Overrides   json.RawMessage `json:"overrides,omitempty"`
}

// DecodeResult 入口解码产物：只读原始 IR 与入口诊断。
type DecodeResult struct {
	Request     *ir.Request        `json:"request"`
	Diagnostics []codec.Diagnostic `json:"diagnostics,omitempty"`
}

// EncodeResult 一次 Attempt 的编码产物。
type EncodeResult struct {
	Body        []byte             `json:"body"`
	Diagnostics []codec.Diagnostic `json:"diagnostics,omitempty"`
}

// UnsupportedSemanticError 是 Strict 模式遇到真实语义丢失时的拒绝错误。
type UnsupportedSemanticError struct {
	Diagnostics []codec.Diagnostic
}

func (e *UnsupportedSemanticError) Error() string {
	return fmt.Sprintf("transformer: strict mode rejects %d lossy diagnostic(s)", len(e.Diagnostics))
}

// UnknownProtocolError 协议名未注册。
type UnknownProtocolError struct {
	Name      string
	Direction string
}

func (e *UnknownProtocolError) Error() string {
	return fmt.Sprintf("transformer: protocol %q not registered for %s", e.Name, e.Direction)
}

type options struct {
	strict bool
}

// Option 门面配置。
type Option func(*options)

// WithStrict 开启 Strict 策略：真实语义丢失即拒绝（设计文档 §6.5）。
func WithStrict(strict bool) Option {
	return func(o *options) { o.strict = strict }
}

// Transformer 公共门面。注册表在 init 期装配，运行期只读。
type Transformer struct {
	strict bool
}

// New 建门面。当前无失败路径，保留 error 以兼容未来选项校验。
func New(opts ...Option) (*Transformer, error) {
	o := options{}
	for _, fn := range opts {
		fn(&o)
	}
	return &Transformer{strict: o.strict}, nil
}

// Inbound / Outbound 按名称查方向 codec。
func (t *Transformer) Inbound(name string) (codec.InboundCodec, bool) {
	return codec.Inbound(name)
}

func (t *Transformer) Outbound(name string) (codec.OutboundCodec, bool) {
	return codec.Outbound(name)
}

// ProtocolInfo 管理面能力快照条目。
type ProtocolInfo struct {
	Name     string             `json:"name"`
	Inbound  bool               `json:"inbound"`
	Outbound bool               `json:"outbound"`
	Caps     codec.Capabilities `json:"caps"`
}

// Protocols 返回方向矩阵与能力快照，从注册表枚举而非手写清单。
func (t *Transformer) Protocols() []ProtocolInfo {
	names := map[string]bool{}
	for _, n := range codec.InboundNames() {
		names[n] = true
	}
	for _, n := range codec.OutboundNames() {
		names[n] = true
	}
	out := make([]ProtocolInfo, 0, len(names))
	for n := range names {
		info := ProtocolInfo{Name: n}
		if c, ok := codec.Inbound(n); ok {
			info.Inbound = true
			_ = c
		}
		if c, ok := codec.Outbound(n); ok {
			info.Outbound = true
			info.Caps = c.Caps()
		}
		out = append(out, info)
	}
	// 稳定顺序便于落库比对与 UI 展示。
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j].Name < out[i].Name {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

// DecodeRequest 入口解码：产出只读原始 IR，不执行目标 Shape。
func (t *Transformer) DecodeRequest(name string, body []byte) (DecodeResult, error) {
	c, ok := codec.Inbound(name)
	if !ok {
		return DecodeResult{}, &UnknownProtocolError{Name: name, Direction: "inbound"}
	}
	req, err := c.DecodeRequest(body)
	if err != nil {
		return DecodeResult{}, err
	}
	// DrainDecodeNotes 取走即清空：本诊断列表是这批入站注记的唯一上报处，
	// 后续 EncodeRequestFrom 再 Clone 也不会把它们当编码期说明重报一次（F-02）。
	return DecodeResult{
		Request:     req,
		Diagnostics: codec.DiagnosticsFromNotes(ir.DrainDecodeNotes(req), name, "", codec.StageDecodeRequest),
	}, nil
}

// EncodeRequest 一次 Attempt 的编码：深克隆原始 IR → 写 native model →
// 目标协议编码 → defaults/overrides wire 参数层。Strict 下真实丢失即拒绝。
// 入口协议未知时诊断 From 为空；需要完整 From/To 时用 EncodeRequestFrom。
func (t *Transformer) EncodeRequest(req *ir.Request, target Target) (EncodeResult, error) {
	return t.EncodeRequestFrom("", req, target)
}

// EncodeRequestFrom 同 EncodeRequest，额外声明入口协议供诊断 From 字段。
func (t *Transformer) EncodeRequestFrom(inbound string, req *ir.Request, target Target) (EncodeResult, error) {
	c, ok := codec.Outbound(target.Protocol)
	if !ok {
		return EncodeResult{}, &UnknownProtocolError{Name: target.Protocol, Direction: "outbound"}
	}
	attempt := req.Clone()
	attempt.Model = target.NativeModel

	// 来源无关结构治理在进入目标 Shape 之前执行一次（F-01），只作用于本次
	// Attempt 克隆件。裸 InboundCodec.DecodeRequest 直接传入的调用方若仍带
	// DecodeNotes，在此排干并按真实 StageDecodeRequest 归位（F-02）；门面
	// DecodeRequest 已排干的正常路径此处为空，不会双报。
	var preDiags []codec.Diagnostic
	if rawNotes := ir.DrainDecodeNotes(attempt); len(rawNotes) > 0 {
		preDiags = append(preDiags, codec.DiagnosticsFromNotes(rawNotes, inbound, "", codec.StageDecodeRequest)...)
	}
	preDiags = append(preDiags, codec.DiagnosticsFromNotes(
		ir.Sanitize(attempt), inbound, target.Protocol, codec.StageEncodeRequest)...)

	var body []byte
	var notes []string
	var err error
	if lossy, ok := c.(codec.LossyEncoder); ok {
		body, notes, err = lossy.EncodeRequestLossy(attempt)
	} else {
		body, err = c.EncodeRequest(attempt)
	}
	if err != nil {
		return EncodeResult{}, err
	}
	diags := append(preDiags, codec.DiagnosticsFromNotes(notes, inbound, target.Protocol, codec.StageEncodeRequest)...)

	// wireparam 覆盖也属于编码 Attempt 的一部分：先做带分级守卫与 wire
	// 不变量回退的 ApplySafe，再对全量诊断跑 Strict 终检（F-04），杜绝
	// Overrides 在 Strict 检查之后制造 max_tokens/budget_tokens 冲突或
	// 覆写结构容器。Policy 取目标协议 Caps，与 Shape 判定同源。
	caps := c.Caps()
	body, paramNotes, err := wireparam.ApplySafe(body, target.Defaults, target.Overrides, wireparam.Policy{
		Protocol:                 target.Protocol,
		MinThinkingBudget:        caps.MinThinkingBudget,
		MaxTemperature:           caps.MaxTemperature,
		ThinkingExcludesSampling: caps.ThinkingExcludesSampling,
	})
	if err != nil {
		return EncodeResult{}, err
	}
	diags = append(diags, codec.DiagnosticsFromNotes(paramNotes, inbound, target.Protocol, codec.StageEncodeRequest)...)
	if t.strict && codec.HasLoss(diags) {
		return EncodeResult{}, &UnsupportedSemanticError{Diagnostics: diags}
	}
	return EncodeResult{Body: body, Diagnostics: diags}, nil
}

// NewBridge 建纯事件桥：上游按目标协议解码，客户端按入口协议编码。
// 两个 codec 实例各自独立，每流新建状态机。
func (t *Transformer) NewBridge(in, out string, req *ir.Request) (*bridge.Stream, error) {
	ic, ok := codec.Inbound(in)
	if !ok {
		return nil, &UnknownProtocolError{Name: in, Direction: "inbound"}
	}
	oc, ok := codec.Outbound(out)
	if !ok {
		return nil, &UnknownProtocolError{Name: out, Direction: "outbound"}
	}
	s := bridge.New(oc.NewStreamDecoder(), ic.NewStreamEncoder(req))
	s.SetProtocols(out, in)
	// 出站协议若清洗了工具名（如 Anthropic 禁点号），响应侧经同一正反映射表
	// 把上游回的清洗名还原为客户端原名，闭环 R9-12。
	if req != nil {
		_, reverse := codec.ToolNameRewrites(req, oc.Caps())
		s.SetToolNameReverse(reverse)
	}
	return s, nil
}

// RestoreResponseToolNames 非流式响应还原：上游按 upstreamProtocol 编码请求时若清洗了
// req 的工具名（与 EncodeRequestFrom 的 ShapeRequest 同源），把上游响应里的清洗名
// 原地还原为客户端原名，返回还原的工具块数。
func (t *Transformer) RestoreResponseToolNames(resp *ir.Response, req *ir.Request, upstreamProtocol string) int {
	oc, ok := codec.Outbound(upstreamProtocol)
	if !ok || req == nil || resp == nil {
		return 0
	}
	_, reverse := codec.ToolNameRewrites(req, oc.Caps())
	return codec.RestoreToolNamesInResponse(resp, reverse)
}
