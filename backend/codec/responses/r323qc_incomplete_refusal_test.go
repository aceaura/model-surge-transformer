package responses

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// 轮次323 W23 Lane C：responses 上游 status:"incomplete" 但 incomplete_details
// 不带显式 reason、输出里却含拒答 part 时，stopReasonFor 此前先命中「无 reason
// 的 incomplete → max_tokens」兜底，把一次内容拦截误判成预算截断。这与
// anthropic 的 refusal→content_filter、本族 completed+拒答→content_filter 分叉
// （outputHasRefusal 注释明确要求「同一次拒答在不同入站协议上得到相同 stop_reason」），
// 且 max_tokens 会指引客户端「抬输出预算重试」——对拒答徒劳。显式 incomplete_details.
// reason 仍是上游更明确的表态，优先级不变；content_filter 与 max_tokens 同样不驱动
// 工具执行，未完成响应的工具截断保护不受影响。流式路径同步对齐（流里见过拒答但
// 收尾快照 output 为空时，无显式 reason 的 incomplete 也改判 content_filter）。

func r323qcRefusalItem() wireRespItem {
	return wireRespItem{
		Type:    itemMessage,
		Content: json.RawMessage(`[{"type":"refusal","refusal":"I cannot do that."}]`),
	}
}

// 核心（单元）：无显式 reason 的 incomplete + 拒答 → content_filter。
func TestR323QCIncompleteRefusalIsContentFilter(t *testing.T) {
	r := &wireResponse{Status: "incomplete", Output: []wireRespItem{r323qcRefusalItem()}}
	if got := stopReasonFor(r); got != ir.StopContentFilter {
		t.Errorf("无 reason 的 incomplete+拒答 stopReasonFor=%q，想要 content_filter", got)
	}
}

// 核心（非流式端到端）：DecodeResponseLossy 同口径。
func TestR323QCIncompleteRefusalNonStreaming(t *testing.T) {
	body := `{"id":"r1","object":"response","status":"incomplete","output":[
	  {"type":"message","role":"assistant","status":"incomplete",
	   "content":[{"type":"refusal","refusal":"I cannot do that."}]}]}`
	resp, _, err := DecodeResponseLossy([]byte(body))
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	if resp.StopReason != ir.StopContentFilter {
		t.Errorf("非流式 incomplete+拒答 StopReason=%q，想要 content_filter", resp.StopReason)
	}
}

// 核心（流式）：response.incomplete 收尾、流里见过拒答、快照 output 为空、
// 无显式 reason → content_filter（与非流式一致）。
func TestR323QCIncompleteRefusalStreaming(t *testing.T) {
	d := newStreamDecoder()
	var agg ir.Aggregator
	feed := func(ev, data string) {
		t.Helper()
		evs, err := d.Feed(ev, data)
		if err != nil {
			t.Fatalf("Feed: %v", err)
		}
		for _, e := range evs {
			agg.Add(e)
		}
	}
	feed("", `{"type":"response.created","response":{"id":"r1","model":"m","status":"in_progress"}}`)
	feed("response.refusal.done", `{"type":"response.refusal.done","output_index":0,"content_index":0,"refusal":"I cannot do that."}`)
	feed("", `{"type":"response.incomplete","response":{"id":"r1","model":"m","status":"incomplete"}}`)
	for _, e := range d.Finish() {
		agg.Add(e)
	}
	if got := agg.Response().StopReason; got != ir.StopContentFilter {
		t.Errorf("流式 incomplete+拒答 StopReason=%q，想要 content_filter", got)
	}
}

// 对照 1：无 reason 的 incomplete、无拒答 → 仍是 max_tokens（兜底不被破坏）。
func TestR323QCControlIncompleteNoRefusalStaysMaxTokens(t *testing.T) {
	r := &wireResponse{Status: "incomplete", IncompleteDetails: &wireIncomplete{}}
	if got := stopReasonFor(r); got != ir.StopMaxTokens {
		t.Errorf("无拒答的 incomplete stopReasonFor=%q，想要 max_tokens", got)
	}
}

// 对照 2：显式 incomplete_details.reason=max_output_tokens 即便伴随拒答，
// 仍以上游明确表态为准 → max_tokens（显式 reason 优先级不变）。
func TestR323QCControlExplicitReasonWinsOverRefusal(t *testing.T) {
	r := &wireResponse{Status: "incomplete",
		IncompleteDetails: &wireIncomplete{Reason: "max_output_tokens"},
		Output:            []wireRespItem{r323qcRefusalItem()}}
	if got := stopReasonFor(r); got != ir.StopMaxTokens {
		t.Errorf("显式 max_output_tokens+拒答 stopReasonFor=%q，想要 max_tokens", got)
	}
}

// 对照 3：completed + 拒答 → content_filter（既有行为保持）。
func TestR323QCControlCompletedRefusalContentFilter(t *testing.T) {
	r := &wireResponse{Status: "completed", Output: []wireRespItem{r323qcRefusalItem()}}
	if got := stopReasonFor(r); got != ir.StopContentFilter {
		t.Errorf("completed+拒答 stopReasonFor=%q，想要 content_filter", got)
	}
}

// 对照 4：无 reason 的 incomplete + function_call（无拒答）→ max_tokens
//（未完成响应的工具截断保护不被破坏，客户端不执行半截工具）。
func TestR323QCControlIncompleteToolStaysMaxTokens(t *testing.T) {
	r := &wireResponse{Status: "incomplete", Output: []wireRespItem{{Type: itemFunctionCall}}}
	if got := stopReasonFor(r); got != ir.StopMaxTokens {
		t.Errorf("incomplete+function_call stopReasonFor=%q，想要 max_tokens", got)
	}
}
