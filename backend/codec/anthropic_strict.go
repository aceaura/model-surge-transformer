package codec

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/codec/schemadialect"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// shapeAnthropicStrictSchemas 实现 R7-B2：Anthropic 的 strict 工具 input_schema 与
// output_config.format.schema 共用一套语法编译器与全请求预算。原样发送未清洗 schema
// 会触发上游 400（oneOf 不支持、minimum/maxLength 等关键字被拒、additionalProperties
// 必须为 false、开放 map/循环 $ref/lookaround/超预算整单被拒）。
//
// 处置顺序：
//  1. output_config.format.schema 恒严格且无 strict 开关，先做语法清洗（不可编译约束含
//     lookaround pattern 移入 description 并记有损），再对清洗后字节复检；若仍不可编译
//     （如循环/不可解析 $ref、超单 schema 预算），省略 output_config.format 保住请求并报有损。
//  2. strict 工具逐个在清洗前做可编译性预检：不可编译者剥离 strict（保留原 schema 与完整约束，
//     不静默收窄开放 map），记有损。
//  3. 剩余 strict 工具连同 output_config schema 合并计算全请求语法预算；超预算则全部剥离 strict
//     （保留原 schema），记一条有损说明，绝不因 strict 增强把原本能跑通的请求拖成 400。
//  4. 只有最终保留 strict:true 的工具才写入清洗后的 schema。
func shapeAnthropicStrictSchemas(req *ir.Request, c *noteCollector) {
	// 0) 模型代际与请求上下文互斥门控：上游 400 时先做语法清洗也是白费。
	if rf := req.ResponseFormat; rf != nil && rf.Kind == ir.ResponseFormatSchema && rf.Schema != "" {
		if why, blocked := anthropicOutputFormatBlocked(req); blocked {
			req.ResponseFormat = nil
			c.replaceLoss("response_format schema", why)
		}
	}
	// 1) output_config.format.schema
	var rfMetrics schemadialect.AnthropicGrammarMetrics
	if rf := req.ResponseFormat; rf != nil && rf.Kind == ir.ResponseFormatSchema && rf.Schema != "" {
		sr := schemadialect.SanitizeAnthropicSchema([]byte(rf.Schema))
		// 可编译性预检跑在清洗后字节上：patternProperties/format/minLength 等
		// 已被清洗器移入 description 的约束不再误报不可编译（与 strict 工具同理）。
		checkRaw := []byte(rf.Schema)
		if sr.Changed {
			checkRaw = sr.Out
		}
		if reason := schemadialect.AnthropicStrictUnfitReason(checkRaw); reason != "" {
			// output_config.format 没有 strict 开关，语法编译失败整单 400；剥离该槽位
			// 保住对话请求本身，并显式记有损（模型不再受该 JSON Schema 语法约束）。
			req.ResponseFormat = nil
			c.replaceLoss("response_format schema", "omitted Anthropic output_config.format because schema still cannot compile in strict grammar after normalization ("+reason+"); request is sent without grammar-enforced output schema")
		} else {
			rfMetrics = sr.Metrics
			if sr.Changed {
				rf.Schema = string(sr.Out)
			}
			if sr.Relaxed {
				c.replaceLoss("response_format schema", "constraints not compiled by Anthropic structured output grammar were relaxed: "+strings.Join(sr.RelaxReasons, "; "))
			} else if len(sr.RewriteReasons) > 0 {
				c.rewrite("response_format schema", "schema normalized for Anthropic structured output grammar: "+strings.Join(sr.RewriteReasons, "; "))
			}
		}
	}

	type strictCandidate struct {
		idx int
		sr  schemadialect.AnthropicSanitizeResult
	}
	var candidates []strictCandidate
	for i := range req.Tools {
		t := &req.Tools[i]
		if t.ServerType != "" || t.Strict == nil || !*t.Strict {
			continue
		}
		raw := t.Schema
		if strings.TrimSpace(raw) == "" {
			raw = emptyObjectSchema
		}
		sr := schemadialect.SanitizeAnthropicSchema([]byte(raw))
		if reason := schemadialect.AnthropicStrictUnfitReason([]byte(raw)); reason != "" {
			// SanitizeAnthropicSchema 可把非白名单 format、lookaround pattern 等纯约束移入
			// description 而不收窄对象语义；这类清洗后即可编译的 schema 应保留 strict 并落
			// 清洗后 schema（与上方 output_config 先清洗后复检同口径）。显式开放对象
			// （additionalProperties:true/schema 或 patternProperties）清洗会收窄为
			// additionalProperties:false，仍按原纪律剥 strict 并保留原 schema。
			postFit := sr.Changed && schemadialect.AnthropicStrictUnfitReason(sr.Out) == ""
			if !postFit || anthropicSchemaHasExplicitOpenObject([]byte(raw)) {
				t.Strict = nil
				c.put(fmt.Sprintf("dropped strict flag on tool %q (%s cannot compile its schema in strict grammar: %s); tool schema is preserved in full but arguments are no longer guaranteed to validate", t.Name, ProtocolAnthropic, reason))
				continue
			}
		}
		if sr.Changed {
			// 清洗会把 oneOf 合并成 anyOf，清洗后再复核一次结构可编译性，防清洗引入兄弟冲突。
			if reason := schemadialect.AnthropicStrictUnfitReason(sr.Out); reason != "" {
				t.Strict = nil
				c.put(fmt.Sprintf("dropped strict flag on tool %q (%s cannot compile its schema in strict grammar after normalization: %s); tool schema is preserved in full but arguments are no longer guaranteed to validate", t.Name, ProtocolAnthropic, reason))
				continue
			}
		}
		candidates = append(candidates, strictCandidate{idx: i, sr: sr})
	}
	if len(candidates) == 0 {
		return
	}

	// 3) 合并预算核算（output_config schema 始终参与语法编译）。
	toolsN := len(candidates)
	opt, uni, branches := rfMetrics.Optional, rfMetrics.Union, rfMetrics.Branches
	for _, cand := range candidates {
		opt += cand.sr.Metrics.Optional
		uni += cand.sr.Metrics.Union
		branches += cand.sr.Metrics.Branches
	}
	overTools := toolsN > schemadialect.AnthropicMaxStrictTools
	overOpt := opt > schemadialect.AnthropicMaxOptionalParams
	overUni := uni > schemadialect.AnthropicMaxUnionParams
	overBranch := branches > schemadialect.AnthropicMaxGrammarBranches
	if overTools || overOpt || overUni || overBranch {
		names := make([]string, 0, toolsN)
		for _, cand := range candidates {
			t := &req.Tools[cand.idx]
			names = append(names, t.Name)
			t.Strict = nil
		}
		c.put(fmt.Sprintf(
			"dropped strict flag on %d tool(s) (%s: %s): combined strict tools plus output schema exceeded Anthropic grammar budget (strict tools %d/%d, optional params %d/%d, union params %d/%d, grammar branches %d/%d); tool schemas are preserved in full without strict validation",
			toolsN, ProtocolAnthropic, strings.Join(names, ", "),
			toolsN, schemadialect.AnthropicMaxStrictTools,
			opt, schemadialect.AnthropicMaxOptionalParams,
			uni, schemadialect.AnthropicMaxUnionParams,
			branches, schemadialect.AnthropicMaxGrammarBranches,
		))
		return
	}

	// 4) 保留 strict 的工具应用清洗后 schema。
	for _, cand := range candidates {
		t := &req.Tools[cand.idx]
		sr := cand.sr
		if sr.Changed {
			t.Schema = string(sr.Out)
		}
		if sr.Relaxed {
			c.replaceLoss("tool schema", fmt.Sprintf("strict tool %q grammar constraints relaxed: %s (constraints moved to description still advise the model)", t.Name, strings.Join(sr.RelaxReasons, "; ")))
		} else if len(sr.RewriteReasons) > 0 {
			c.rewrite("tool schema", fmt.Sprintf("strict tool %q schema normalized: %s", t.Name, strings.Join(sr.RewriteReasons, "; ")))
		}
	}
}

// anthropicSchemaHasExplicitOpenObject 报告 schema 是否声明了显式开放对象
// （additionalProperties:true/子 schema 或 patternProperties）。这些节点经
// SanitizeAnthropicSchema 闭合为 additionalProperties:false 属于约束收窄，
// strict 预检仍按原规则剥 strict 并保留原 schema。
func anthropicSchemaHasExplicitOpenObject(raw []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var root any
	if dec.Decode(&root) != nil {
		return false
	}
	var walk func(x any) bool
	walk = func(x any) bool {
		m, ok := x.(map[string]any)
		if !ok {
			return false
		}
		if ap, ok := m["additionalProperties"]; ok {
			if b, isB := ap.(bool); isB && b {
				return true
			}
			if _, isM := ap.(map[string]any); isM {
				return true
			}
		}
		if _, hasPP := m["patternProperties"]; hasPP {
			return true
		}
		for _, k := range []string{"properties", "$defs", "definitions", "patternProperties"} {
			if sub, ok := m[k].(map[string]any); ok {
				for _, sv := range sub {
					if walk(sv) {
						return true
					}
				}
			}
		}
		for _, k := range []string{"items", "additionalProperties", "not", "if", "then", "else"} {
			if sub, ok := m[k].(map[string]any); ok && walk(sub) {
				return true
			}
		}
		for _, k := range []string{"anyOf", "oneOf", "allOf", "prefixItems"} {
			if arr, ok := m[k].([]any); ok {
				for _, item := range arr {
					if walk(item) {
						return true
					}
				}
			}
		}
		return false
	}
	return walk(root)
}

// anthropicOutputFormatBlocked 判定 Anthropic output_config.format 在本请求上必吃 400 的情形。
//
// 证据（Bifrost anthropic/utils.go DefaultSupportsNativeStructuredOutput 与
// nativeStructuredOutputAccepted，官方 OpenAPI 参数说明）：
//   - output_config.format 只支持 Claude 4.5 及更新模型（4-5/4.5/4-6/4.6/Opus 4.7+/
//     Opus 5+/Sonnet 5+/Haiku 5+/Fable/Mythos）；Claude 3.x、Sonnet 4、Opus 4/4.1 收到会 400。
//     模型名里识别不出家族时 fail-open（如网关自定义别名），与既有整形纪律一致。
//   - 末条消息为 assistant（prefill）或任一 PDF document 开启 citations.enabled:true 时，
//     Claude 拒收 output_config.format。
func anthropicOutputFormatBlocked(req *ir.Request) (string, bool) {
	m := strings.ToLower(req.Model)
	if anthropicFamilyRecognized(m) && !anthropicSupportsNativeStructuredOutput(m) {
		return fmt.Sprintf("model %s does not support Anthropic output_config.format structured outputs (supported from Claude 4.5 onward), omitted format so the conversation request is not rejected", req.Model), true
	}
	if n := len(req.Messages); n > 0 && req.Messages[n-1].Role == ir.RoleAssistant {
		return "the final message is an assistant prefill and Anthropic rejects output_config.format together with prefill, omitted format so the conversation request is not rejected", true
	}
	for _, msg := range req.Messages {
		for _, b := range msg.Content {
			if b.Media == nil || !b.Media.HasPayload() || SniffMediaType(b.Media) != "application/pdf" {
				continue
			}
			if b.Media.CitationsEnabled != nil && *b.Media.CitationsEnabled {
				return "a document enables citations and Anthropic rejects output_config.format together with enabled citations, omitted format so the conversation request is not rejected", true
			}
		}
	}
	return "", false
}

// anthropicSupportsNativeStructuredOutput 镜像 Bifrost DefaultSupportsNativeStructuredOutput。
func anthropicSupportsNativeStructuredOutput(m string) bool {
	return strings.Contains(m, "4-5") || strings.Contains(m, "4.5") ||
		strings.Contains(m, "4-6") || strings.Contains(m, "4.6") ||
		anthropicIsOpus47Plus(m) || strings.Contains(m, "sonnet-5") ||
		strings.Contains(m, "haiku-5") || anthropicIsFableFamily(m)
}
