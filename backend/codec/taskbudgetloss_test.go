package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// anthropic 的 output_config.task_budget（beta，官方 BetaOutputConfigParam.
// task_budget：{type:"tokens", total, remaining}）是跨上下文会话级 token 预算：
// 客户端做客户端侧 compaction 时用它声明整个会话的 token 总预算并跟踪剩余用量。
// 它是 anthropic 专属维度，外族没有等价槽位。处置须与 mcp_servers/diagnostics
// 同款：同族 anthropic→anthropic 原样回写兑现，跨族整块丢弃并由 DescribeLossy
// 报出。本组用例锁定「收下、同族往返、跨族报出」三段，以及缺席/null/空壳不报。

// r452a3bTaskBudgetBody 构造一条带 output_config.task_budget 的 anthropic 请求。
func r452a3bTaskBudgetBody(taskBudget string) string {
	return `{"model":"claude-sonnet-4-5","max_tokens":64,` +
		`"messages":[{"role":"user","content":"hi"}],` +
		`"output_config":{"task_budget":` + taskBudget + `}}`
}

// r452a3bDecode 解码 anthropic 请求体。
func r452a3bDecode(t *testing.T, body string) *ir.Request {
	t.Helper()
	r, err := anthropic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	return r
}

// r452a3bSameFamily 把 IR 请求经 anthropic 出站编码器回写，返回解析后的请求体。
func r452a3bSameFamily(t *testing.T, r *ir.Request) map[string]any {
	t.Helper()
	oc, ok := codec.Outbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("anthropic outbound 未注册")
	}
	raw, err := oc.EncodeRequest(r)
	if err != nil {
		t.Fatalf("anthropic EncodeRequest: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("出站请求体非合法 JSON: %v\n%s", err, raw)
	}
	return m
}

// r452a3bTaskBudgetOf 从出站请求体里取 output_config.task_budget（缺席返回 nil）。
func r452a3bTaskBudgetOf(m map[string]any) map[string]any {
	oc, _ := m["output_config"].(map[string]any)
	if oc == nil {
		return nil
	}
	tb, _ := oc["task_budget"].(map[string]any)
	return tb
}

// r452a3bNotes 汇总某出站协议的有损说明。
func r452a3bNotes(t *testing.T, r *ir.Request, name string) string {
	t.Helper()
	oc, ok := codec.Outbound(name)
	if !ok {
		t.Fatalf("%s outbound 未注册", name)
	}
	return strings.Join(codec.DescribeLossy(r, name, oc.Caps()), "\n")
}

// 同族往返：客户端显式给的 task_budget 必须原样写回 output_config.task_budget，
// 三个子键（type/total/remaining）一个都不能少。静默吞掉会让客户端以为会话预算
// 生效了，上游却按无预算运行。
func TestR452A3B1SameFamilyRoundtrip(t *testing.T) {
	r := r452a3bDecode(t, r452a3bTaskBudgetBody(`{"type":"tokens","total":50000,"remaining":40000}`))
	m := r452a3bSameFamily(t, r)
	tb := r452a3bTaskBudgetOf(m)
	if tb == nil {
		t.Fatalf("同族回写丢失 output_config.task_budget：%v", m)
	}
	if tb["type"] != "tokens" {
		t.Errorf("task_budget.type 漂移：%v", tb)
	}
	if total, _ := tb["total"].(float64); total != 50000 {
		t.Errorf("task_budget.total 漂移：%v", tb)
	}
	if rem, _ := tb["remaining"].(float64); rem != 40000 {
		t.Errorf("task_budget.remaining 漂移：%v", tb)
	}
}

// 跨族报出：三个外族没有会话级预算槽位，整块丢弃必须报出；anthropic 自家接得住，
// 报了就是谎报。
func TestR452A3B2CrossFamilyLossNote(t *testing.T) {
	r := r452a3bDecode(t, r452a3bTaskBudgetBody(`{"type":"tokens","total":50000,"remaining":40000}`))
	for _, name := range []string{codec.ProtocolChatCompletions, codec.ProtocolResponses, codec.ProtocolGemini} {
		got := r452a3bNotes(t, r, name)
		if !strings.Contains(got, "task_budget") {
			t.Errorf("%s 应报 output_config.task_budget 丢失：%q", name, got)
		}
	}
	self := r452a3bNotes(t, r, codec.ProtocolAnthropic)
	if strings.Contains(self, "task_budget") {
		t.Errorf("anthropic 自家误报 task_budget：%q", self)
	}
}

// 控制组：缺席 / 显式 null / 空壳 {} 都不承载预算声明，同族不得凭空造键，
// 跨族不得报假阳性。空壳的 total/type 是官方必填键，{} 等于没声明。
func TestR452A3B3ControlAbsentNullEmpty(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"absent", `{"model":"claude-sonnet-4-5","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`},
		{"null", r452a3bTaskBudgetBody(`null`)},
		{"empty-shell", r452a3bTaskBudgetBody(`{}`)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := r452a3bDecode(t, c.body)
			m := r452a3bSameFamily(t, r)
			if tb := r452a3bTaskBudgetOf(m); tb != nil {
				t.Errorf("%s: 不该凭空写出 task_budget：%v", c.name, tb)
			}
			for _, name := range []string{codec.ProtocolChatCompletions, codec.ProtocolResponses, codec.ProtocolGemini} {
				if got := r452a3bNotes(t, r, name); strings.Contains(got, "task_budget") {
					t.Errorf("%s: %s 不该报 task_budget 假阳性：%q", c.name, name, got)
				}
			}
		})
	}
}
