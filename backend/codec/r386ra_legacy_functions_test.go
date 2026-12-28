package codec_test

// Placement: backend/codec/r386ra_legacy_functions_test.go
// Package: codec_test
//
// 车道 A：chat 旧版函数调用历史（deprecated function_call +
// role:"function" 结果消息）的入站采集与跨族配对。
//
// 根因：chatcompletions/decode_request.go 的 appendMessage 只认 role:"tool"，
// 废弃的 role:"function" 结果消息落进 default 被 400「unknown role」拒掉——
// 请求级 functions/function_call、助手消息 function_call、响应侧 function_call
// 全都已采集，唯独配套的结果消息进不来，完整的旧版多轮函数对话整段打不通。
// 同时助手历史里的 function_call 解出空 id（请求侧无合成，响应侧早有）：
// chat/anthropic/responses 出站必填调用 id，空 id 上游 400；空 id 也不进
// 配对索引，结果消息会被当孤儿降级。
//
// 修复：解码期按 codec.SynthToolID 合成配对 id（seq 全请求递增防跨轮撞号），
// role:"function" 按函数名 FIFO 认领最近未应答的废弃调用（与 gemini 入站
// functionResponse 按名配合同规）；认领不到留空 id 由 ir.Sanitize 降级成
// 文本并注记，内容不丢。函数名不落消息级 Name（那是发送者身份槽）。

import (
	"encoding/json"
	"strings"
	"testing"

	transformer "github.com/aceaura/model-surge-transformer/backend"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// r386raLegacyConversation 是官方 deprecated 函数调用的完整两轮历史：
// 助手用 function_call（无 tool_calls、无 id）宣告调用，客户端用
// role:"function"（name 标识函数，无 tool_call_id）回结果。
const r386raLegacyConversation = `{"model":"gpt-4","messages":[
	{"role":"user","content":"weather in SF?"},
	{"role":"assistant","content":null,"function_call":{"name":"get_weather","arguments":"{\"city\":\"SF\"}"}},
	{"role":"function","name":"get_weather","content":"sunny"},
	{"role":"user","content":"and NYC?"},
	{"role":"assistant","content":null,"function_call":{"name":"get_weather","arguments":"{\"city\":\"NYC\"}"}},
	{"role":"function","name":"get_weather","content":"rainy"}
]}`

func r386raTransformer(t *testing.T) *transformer.Transformer {
	t.Helper()
	tr, err := transformer.New()
	if err != nil {
		t.Fatalf("transformer.New: %v", err)
	}
	return tr
}

func r386raDecode(t *testing.T, tr *transformer.Transformer, body string) *ir.Request {
	t.Helper()
	dec, err := tr.DecodeRequest("chat_completions", []byte(body))
	if err != nil {
		t.Fatalf("DecodeRequest(chat_completions): %v\nbody: %s", err, body)
	}
	return dec.Request
}

func r386raEncode(t *testing.T, tr *transformer.Transformer, req *ir.Request, target string) ([]byte, []codec.Diagnostic) {
	t.Helper()
	model := "gpt-5.2"
	switch target {
	case "anthropic":
		model = "claude-sonnet-4-5"
	case "gemini":
		model = "gemini-2.5-pro"
	}
	res, err := tr.EncodeRequestFrom("chat_completions", req, transformer.Target{Protocol: target, NativeModel: model})
	if err != nil {
		t.Fatalf("EncodeRequestFrom %s: %v", target, err)
	}
	return res.Body, res.Diagnostics
}

func r386raNoLossDiag(t *testing.T, diags []codec.Diagnostic, target string) {
	t.Helper()
	for _, d := range diags {
		if d.Severity == codec.SeverityLoss {
			t.Errorf("%s: 良构旧版函数历史不该有 loss 诊断: %s", target, d.Reason)
		}
	}
}

// TestR386RALegacyFunctionRoleAccepted 守入站采集：role:"function" 结果消息
// 是官方废弃但合法的历史形态，不得 400 拒掉；结果内容进 IR 工具结果块。
func TestR386RALegacyFunctionRoleAccepted(t *testing.T) {
	tr := r386raTransformer(t)
	req := r386raDecode(t, tr, r386raLegacyConversation)

	var results []*ir.ToolResult
	var uses []*ir.ToolUse
	for _, m := range req.Messages {
		for _, b := range m.Content {
			switch b.Type {
			case ir.BlockToolResult:
				results = append(results, b.ToolResult)
			case ir.BlockToolUse:
				uses = append(uses, b.ToolUse)
			}
		}
	}
	if len(results) != 2 || len(uses) != 2 {
		t.Fatalf("旧版函数历史采集不全: uses=%d results=%d", len(uses), len(results))
	}
	if results[0].Content == nil || results[1].Content == nil {
		t.Fatalf("结果内容为空: %+v / %+v", results[0], results[1])
	}
	// 配对 id 必须非空且逐轮一致：第一轮 call↔sunny，第二轮 call↔rainy。
	for i := range uses {
		if uses[i].ID == "" {
			t.Fatalf("第 %d 轮废弃 function_call 解出空 id（出站必填 id 会 400）", i+1)
		}
		if results[i].ToolUseID != uses[i].ID {
			t.Fatalf("第 %d 轮结果配对错误: result=%q use=%q", i+1, results[i].ToolUseID, uses[i].ID)
		}
	}
	if uses[0].ID == uses[1].ID {
		t.Fatalf("前后两轮同名调用撞 id: %q", uses[0].ID)
	}
	if uses[0].Name != "get_weather" || uses[0].Input != `{"city":"SF"}` {
		t.Fatalf("第一轮调用载荷被改写: %+v", uses[0])
	}
	if uses[1].Input != `{"city":"NYC"}` {
		t.Fatalf("第二轮调用载荷被改写: %+v", uses[1])
	}
}

// TestR386RALegacyCallIDSynthesized 守助手历史 function_call 的 id 合成：
// 即使没有结果消息（悬空调用），解码也不得留空 id——空 id 出站会被
// chat/anthropic/responses 上游按必填字段拒收。
func TestR386RALegacyCallIDSynthesized(t *testing.T) {
	tr := r386raTransformer(t)
	body := `{"model":"gpt-4","messages":[
		{"role":"user","content":"weather?"},
		{"role":"assistant","content":null,"function_call":{"name":"get_weather","arguments":"{\"city\":\"SF\"}"}}
	]}`
	req := r386raDecode(t, tr, body)
	var use *ir.ToolUse
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.Type == ir.BlockToolUse {
				use = b.ToolUse
			}
		}
	}
	if use == nil {
		t.Fatal("废弃 function_call 蒸发")
	}
	if use.ID == "" {
		t.Fatal("废弃 function_call 解出空 id：chat/anthropic/responses 出站必填调用 id，空 id 上游 400")
	}
	if use.Name != "get_weather" || use.Input != `{"city":"SF"}` {
		t.Fatalf("载荷被改写: %+v", use)
	}
}

// TestR386RALegacyCrossFamilyPairing 守跨族投影：四族出站都必须把废弃
// 调用与结果配成对（chat tool_call_id / anthropic tool_use_id /
// responses call_id / gemini 按名），内容逐字保留，无 loss。
// 用单轮历史：两轮历史里结果消息与下一轮提问是相邻 user，会触发
// mergeAdjacentRoles 的合并注记（既有治理，与本修复无关），干扰判据。
func TestR386RALegacyCrossFamilyPairing(t *testing.T) {
	tr := r386raTransformer(t)
	single := `{"model":"gpt-4","messages":[
		{"role":"user","content":"weather in SF?"},
		{"role":"assistant","content":null,"function_call":{"name":"get_weather","arguments":"{\"city\":\"SF\"}"}},
		{"role":"function","name":"get_weather","content":"sunny"}
	]}`
	req := r386raDecode(t, tr, single)

	t.Run("chat_completions", func(t *testing.T) {
		body, diags := r386raEncode(t, tr, req, "chat_completions")
		r386raNoLossDiag(t, diags, "chat_completions")
		var m struct {
			Messages []struct {
				Role      string          `json:"role"`
				Content   json.RawMessage `json:"content"`
				ToolCalls []struct {
					ID       string `json:"id"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
				ToolCallID string `json:"tool_call_id"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(body, &m); err != nil {
			t.Fatalf("chat body: %v\n%s", err, body)
		}
		var callIDs []string
		var resultIDs []string
		var resultTexts []string
		for _, msg := range m.Messages {
			for _, tc := range msg.ToolCalls {
				if tc.ID == "" {
					t.Fatalf("chat 出站 tool_calls 缺 id（上游必填）: %s", body)
				}
				callIDs = append(callIDs, tc.ID)
			}
			if msg.Role == "tool" {
				resultIDs = append(resultIDs, msg.ToolCallID)
				var s string
				if err := json.Unmarshal(msg.Content, &s); err == nil {
					resultTexts = append(resultTexts, s)
				}
			}
		}
		if len(callIDs) != 1 || len(resultIDs) != 1 {
			t.Fatalf("chat 调用/结果数不对: calls=%v results=%v\n%s", callIDs, resultIDs, body)
		}
		if resultIDs[0] != callIDs[0] {
			t.Fatalf("chat 配对错: call=%q result=%q", callIDs[0], resultIDs[0])
		}
		if len(resultTexts) != 1 || resultTexts[0] != "sunny" {
			t.Fatalf("chat 结果内容丢失/改写: %v", resultTexts)
		}
	})

	t.Run("anthropic", func(t *testing.T) {
		body, diags := r386raEncode(t, tr, req, "anthropic")
		r386raNoLossDiag(t, diags, "anthropic")
		var m struct {
			Messages []struct {
				Role    string `json:"role"`
				Content []struct {
					Type      string `json:"type"`
					ID        string `json:"id"`
					ToolUseID string `json:"tool_use_id"`
					Name      string `json:"name"`
				} `json:"content"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(body, &m); err != nil {
			t.Fatalf("anthropic body: %v\n%s", err, body)
		}
		var useIDs, resultIDs []string
		for _, msg := range m.Messages {
			for _, b := range msg.Content {
				switch b.Type {
				case "tool_use":
					if b.ID == "" {
						t.Fatalf("anthropic tool_use 缺 id: %s", body)
					}
					useIDs = append(useIDs, b.ID)
				case "tool_result":
					resultIDs = append(resultIDs, b.ToolUseID)
				}
			}
		}
		if len(useIDs) != 1 || len(resultIDs) != 1 {
			t.Fatalf("anthropic 调用/结果数不对: %v / %v\n%s", useIDs, resultIDs, body)
		}
		if resultIDs[0] != useIDs[0] {
			t.Fatalf("anthropic 配对错: use=%q result=%q", useIDs[0], resultIDs[0])
		}
	})

	t.Run("responses", func(t *testing.T) {
		body, diags := r386raEncode(t, tr, req, "responses")
		r386raNoLossDiag(t, diags, "responses")
		var m struct {
			Input []struct {
				Type   string `json:"type"`
				CallID string `json:"call_id"`
				Name   string `json:"name"`
				Output string `json:"output"`
			} `json:"input"`
		}
		if err := json.Unmarshal(body, &m); err != nil {
			t.Fatalf("responses body: %v\n%s", err, body)
		}
		var callIDs, resultIDs []string
		var outputs []string
		for _, it := range m.Input {
			switch it.Type {
			case "function_call":
				if it.CallID == "" {
					t.Fatalf("responses function_call 缺 call_id: %s", body)
				}
				callIDs = append(callIDs, it.CallID)
			case "function_call_output":
				resultIDs = append(resultIDs, it.CallID)
				outputs = append(outputs, it.Output)
			}
		}
		if len(callIDs) != 1 || len(resultIDs) != 1 {
			t.Fatalf("responses 调用/结果数不对: %v / %v\n%s", callIDs, resultIDs, body)
		}
		if resultIDs[0] != callIDs[0] {
			t.Fatalf("responses 配对错: call=%q result=%q", callIDs[0], resultIDs[0])
		}
		if len(outputs) != 1 || outputs[0] != "sunny" {
			t.Fatalf("responses 结果内容丢失/改写: %v", outputs)
		}
	})

	t.Run("gemini", func(t *testing.T) {
		body, diags := r386raEncode(t, tr, req, "gemini")
		r386raNoLossDiag(t, diags, "gemini")
		var m struct {
			Contents []struct {
				Role  string `json:"role"`
				Parts []struct {
					FunctionCall *struct {
						Name string          `json:"name"`
						Args json.RawMessage `json:"args"`
					} `json:"functionCall"`
					FunctionResponse *struct {
						Name     string          `json:"name"`
						Response json.RawMessage `json:"response"`
					} `json:"functionResponse"`
				} `json:"parts"`
			} `json:"contents"`
		}
		if err := json.Unmarshal(body, &m); err != nil {
			t.Fatalf("gemini body: %v\n%s", err, body)
		}
		var callNames, resultNames []string
		var outputs []string
		for _, c := range m.Contents {
			for _, p := range c.Parts {
				if p.FunctionCall != nil {
					callNames = append(callNames, p.FunctionCall.Name)
				}
				if p.FunctionResponse != nil {
					resultNames = append(resultNames, p.FunctionResponse.Name)
					var out struct {
						Output string `json:"output"`
					}
					if err := json.Unmarshal(p.FunctionResponse.Response, &out); err == nil {
						outputs = append(outputs, out.Output)
					}
				}
			}
		}
		if len(callNames) != 1 || len(resultNames) != 1 {
			t.Fatalf("gemini 调用/结果数不对: %v / %v\n%s", callNames, resultNames, body)
		}
		if callNames[0] != "get_weather" || resultNames[0] != "get_weather" {
			t.Fatalf("gemini 按名配对错: call=%q result=%q", callNames[0], resultNames[0])
		}
		if len(outputs) != 1 || outputs[0] != "sunny" {
			t.Fatalf("gemini 结果内容丢失/改写: %v", outputs)
		}
	})
}

// TestR386RAOrphanFunctionResultDemoted 守无宣告方的 function 结果：
// 不得 400，也不得静默丢——降级成文本保留内容并注记（ir.Sanitize 孤儿治理）。
func TestR386RAOrphanFunctionResultDemoted(t *testing.T) {
	tr := r386raTransformer(t)
	body := `{"model":"gpt-4","messages":[
		{"role":"user","content":"hi"},
		{"role":"function","name":"get_weather","content":"sunny"}
	]}`
	req := r386raDecode(t, tr, body)
	out, diags := r386raEncode(t, tr, req, "chat_completions")
	if !strings.Contains(string(out), "sunny") {
		t.Fatalf("孤儿 function 结果内容蒸发: %s", out)
	}
	var noted bool
	for _, d := range diags {
		if strings.Contains(d.Reason, "orphan tool_result") {
			noted = true
		}
	}
	if !noted {
		t.Fatalf("孤儿 function 结果降级无注记: %v", diags)
	}
}

// TestR386RAControlModernToolHistory 是对照组：现代 tool_calls + role:"tool"
// 历史在修复前后都必须原样配对往返（原生 id 逐字保留，不被合成逻辑触碰）。
func TestR386RAControlModernToolHistory(t *testing.T) {
	tr := r386raTransformer(t)
	body := `{"model":"gpt-4","messages":[
		{"role":"user","content":"weather?"},
		{"role":"assistant","content":null,"tool_calls":[{"id":"callWx9kLm2pQ7","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"SF\"}"}}]},
		{"role":"tool","tool_call_id":"callWx9kLm2pQ7","content":"sunny"}
	]}`
	req := r386raDecode(t, tr, body)
	out, diags := r386raEncode(t, tr, req, "chat_completions")
	r386raNoLossDiag(t, diags, "chat_completions(control)")
	if !strings.Contains(string(out), `"id":"callWx9kLm2pQ7"`) ||
		!strings.Contains(string(out), `"tool_call_id":"callWx9kLm2pQ7"`) {
		t.Fatalf("现代工具历史原生 id 被改写: %s", out)
	}
	if !strings.Contains(string(out), "sunny") {
		t.Fatalf("现代工具结果内容丢失: %s", out)
	}
}
