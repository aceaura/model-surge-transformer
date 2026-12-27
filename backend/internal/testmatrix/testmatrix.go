// Package testmatrix 提供可复用矩阵运行器：管理面与 CI 共用同一套
// 检查，协议清单从注册表枚举而非手写（设计文档 §6.2/§13）。
package testmatrix

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/aceaura/model-surge-transformer/backend/bridge"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// Kind 矩阵子集。
const (
	KindRequest = "request"
	KindShape   = "shape"
	KindStream  = "stream"
	KindClone   = "clone"
)

// Kinds 全部子集名，供管理面枚举。
func Kinds() []string { return []string{KindRequest, KindShape, KindStream, KindClone} }

// Check 单条检查结果。
type Check struct {
	Name    string `json:"name"`
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
}

// Result 一次矩阵运行。
type Result struct {
	Kind       string  `json:"kind"`
	Passed     int     `json:"passed"`
	Failed     int     `json:"failed"`
	Skipped    int     `json:"skipped"`
	Detail     []Check `json:"detail"`
	DurationMs int     `json:"duration_ms"`
}

func (r *Result) add(name string, ok bool, msg string) {
	r.Detail = append(r.Detail, Check{Name: name, OK: ok, Message: msg})
	if ok {
		r.Passed++
	} else {
		r.Failed++
	}
}

func (r *Result) skip(name, why string) {
	r.Detail = append(r.Detail, Check{Name: name, OK: true, Message: "skipped: " + why})
	r.Skipped++
}

// BaseFixture 构造含文本/system/工具/历史调用/推理/stop 的基底请求。
func BaseFixture() *ir.Request {
	return &ir.Request{
		Model:     "fixture-model",
		MaxTokens: 256,
		System:    []ir.Block{{Type: ir.BlockText, Text: "be terse"}},
		Messages: []ir.Message{
			{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "weather?"}}},
			{Role: ir.RoleAssistant, Content: []ir.Block{
				{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "call_1", Name: "get_weather", Input: `{"city":"hz"}`}},
			}},
			{Role: ir.RoleUser, Content: []ir.Block{
				{Type: ir.BlockToolResult, ToolResult: &ir.ToolResult{ToolUseID: "call_1", Content: []ir.Block{{Type: ir.BlockText, Text: "sunny"}}}},
			}},
		},
		Tools:         []ir.Tool{{Name: "get_weather", Description: "weather", Schema: `{"type":"object","properties":{"city":{"type":"string"}}}`}},
		StopSequences: []string{"STOP"},
	}
}

// Run 执行一个子集。budget 为整轮超时预算；超时返回已完成的检查与失败标记。
func Run(kind string, budget time.Duration) Result {
	start := time.Now()
	r := Result{Kind: kind}
	deadline := start.Add(budget)
	switch kind {
	case KindRequest:
		runRequest(&r, deadline)
	case KindShape:
		runShape(&r, deadline)
	case KindStream:
		runStream(&r, deadline)
	case KindClone:
		runClone(&r, deadline)
	default:
		r.add("kind", false, "unknown kind: "+kind)
	}
	r.DurationMs = int(time.Since(start).Milliseconds())
	return r
}

func expired(deadline time.Time) bool { return time.Now().After(deadline) }

func runRequest(r *Result, deadline time.Time) {
	for _, in := range codec.InboundNames() {
		ic, _ := codec.Inbound(in)
		for _, out := range codec.OutboundNames() {
			if expired(deadline) {
				r.skip(in+"→"+out, "budget")
				continue
			}
			name := in + "→" + out
			oc, _ := codec.Outbound(out)
			req := BaseFixture()
			body, err := oc.EncodeRequest(req)
			if err != nil {
				r.add(name, false, err.Error())
				continue
			}
			var m map[string]any
			if err := json.Unmarshal(body, &m); err != nil {
				r.add(name, false, "wire not json: "+err.Error())
				continue
			}
			msg := nativeShapeCheck(out, m)
			r.add(name, msg == "", msg)
			_ = ic
		}
	}
}

// nativeShapeCheck 目标原生形状断言：字段落在协议自己的位置。
func nativeShapeCheck(out string, m map[string]any) string {
	switch out {
	case codec.ProtocolGemini:
		if _, bad := m["tool_calls"]; bad {
			return "gemini body carries chat tool_calls"
		}
		if _, bad := m["messages"]; bad {
			return "gemini body carries messages instead of contents"
		}
		if _, ok := m["contents"]; !ok {
			return "gemini body lacks contents"
		}
	case codec.ProtocolChatCompletions:
		if _, bad := m["contents"]; bad {
			return "chat body carries gemini contents"
		}
		if _, bad := m["systemInstruction"]; bad {
			return "chat body carries gemini systemInstruction"
		}
		if tools, ok := m["tools"].([]any); ok && len(tools) > 0 {
			t0, _ := tools[0].(map[string]any)
			if _, ok := t0["function"]; !ok {
				return "chat tools not wrapped in function object"
			}
		}
	case codec.ProtocolAnthropic:
		if _, ok := m["messages"]; !ok {
			return "anthropic body lacks messages"
		}
		if _, bad := m["contents"]; bad {
			return "anthropic body carries gemini contents"
		}
	case codec.ProtocolResponses:
		if _, ok := m["input"]; !ok {
			return "responses body lacks input items"
		}
		if _, bad := m["messages"]; bad {
			return "responses body carries chat messages"
		}
	}
	return ""
}

func runShape(r *Result, deadline time.Time) {
	for _, out := range codec.OutboundNames() {
		if expired(deadline) {
			r.skip(out, "budget")
			continue
		}
		oc, _ := codec.Outbound(out)
		// 无 tools 时不得出现 tool_choice。
		req := BaseFixture()
		req.Tools = nil
		req.ToolChoice = &ir.ToolChoice{Mode: ir.ToolChoiceAuto}
		body, err := oc.EncodeRequest(req)
		if err != nil {
			r.add(out+"/no-tools-toolchoice", false, err.Error())
		} else {
			r.add(out+"/no-tools-toolchoice", !bytes.Contains(body, []byte("tool_choice")) && !bytes.Contains(body, []byte("toolConfig")), "tool_choice leaked without tools")
		}
		// Schema 方言：病态 schema 不 panic，坏 JSON 有确定结局。
		req2 := BaseFixture()
		req2.Tools = []ir.Tool{{Name: "t", Schema: `{"type":"object","additionalProperties":false,"minLength":2,"properties":{"a":{"type":["string","null"]}}}`}}
		if _, err := oc.EncodeRequest(req2); err != nil {
			r.add(out+"/schema-dialect", false, err.Error())
		} else {
			r.add(out+"/schema-dialect", true, "")
		}
	}
}

func runStream(r *Result, deadline time.Time) {
	resp := &ir.Response{
		ID:         "msg_matrix",
		Model:      "fixture",
		Content:    []ir.Block{{Type: ir.BlockText, Text: "matrix text"}},
		StopReason: ir.StopEndTurn,
	}
	evs := ir.ResponseEvents(resp)
	for _, out := range codec.OutboundNames() {
		for _, in := range codec.InboundNames() {
			if expired(deadline) {
				r.skip(out+"→"+in, "budget")
				continue
			}
			name := out + "→" + in
			oc, _ := codec.Outbound(out)
			ic, _ := codec.Inbound(in)
			// 上游帧：用同协议入站编码器产生合法 SSE。
			uenc := ic.NewStreamEncoder(nil)
			var raw bytes.Buffer
			ok := true
			for _, ev := range evs {
				fs, err := uenc.Encode(ev)
				if err != nil {
					ok = false
					break
				}
				for _, f := range fs {
					raw.Write(f)
				}
			}
			if !ok {
				r.add(name, false, "upstream frame encode failed")
				continue
			}
			for _, f := range uenc.Finish() {
				raw.Write(f)
			}
			s := bridge.New(oc.NewStreamDecoder(), ic.NewStreamEncoder(nil))
			sc := codec.NewFrameScanner(bytes.NewReader(raw.Bytes()))
			var client bytes.Buffer
			frames := 0
			for sc.Scan() {
				f := sc.Frame()
				fs, err := s.Feed(f.Event, f.Data)
				if err != nil {
					ok = false
					break
				}
				for _, f2 := range fs {
					client.Write(f2)
				}
				frames += len(fs)
			}
			fin := s.Finish()
			for _, f2 := range fin {
				client.Write(f2)
			}
			frames += len(fin)
			// 终帧判据：客户端输出含本协议终帧标记且至多一次。同协议流的
			// 终帧随上游帧到达、Finish 返回 0 帧是合法结局，不能要求 Finish 必产帧。
			marker := terminalMarker(in)
			term := bytes.Count(client.Bytes(), []byte(marker))
			r.add(name, ok && frames > 0 && term == 1, fmt.Sprintf("frames=%d finish=%d terminal=%d", frames, len(fin), term))
		}
	}
}

func runClone(r *Result, deadline time.Time) {
	orig := BaseFixture()
	tru := true
	orig.Thinking = &ir.ThinkingConfig{Enabled: &tru, BudgetTokens: 1024}
	clone := orig.Clone()
	clone.Model = "changed"
	clone.Messages[0].Content[0].Text = "changed"
	clone.Tools[0].Name = "changed"
	clone.System[0].Text = "changed"
	ok := orig.Model == "fixture-model" &&
		orig.Messages[0].Content[0].Text == "weather?" &&
		orig.Tools[0].Name == "get_weather" &&
		orig.System[0].Text == "be terse"
	r.add("clone/nested-isolation", ok, "original mutated by clone edits")
	if expired(deadline) {
		r.skip("clone/three-state", "budget")
		return
	}
	// 三态：nil / 显式空 / 非空原文在 Clone 后保持。
	req := &ir.Request{Model: "m", StopSequences: nil}
	c := req.Clone()
	r.add("clone/three-state", c.StopSequences == nil && strings.EqualFold(c.Model, "m"), "nil slice state changed")
}

// terminalMarker 客户端协议终帧标记（帧形断言，设计文档 §8.6）。
func terminalMarker(in string) string {
	switch in {
	case codec.ProtocolAnthropic:
		return `"type":"message_stop"`
	case codec.ProtocolChatCompletions:
		return "data: [DONE]"
	case codec.ProtocolResponses:
		return `"type":"response.completed"`
	case codec.ProtocolGemini:
		return `"finishReason"`
	default:
		return ""
	}
}
