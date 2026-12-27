package gemini

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// Gemini functionCall.args:null（JSON null 字面量）表示无参调用，应与省略
// args 一样走无参路径（由出站统一补 {} / "{}"），不能当成字符串 "null" 入参。
func TestGeminiArgsNullTreatedAsNoArgs(t *testing.T) {
	raw := `{"responseId":"resp-gem","modelVersion":"gemini-2.5-pro","candidates":[{"content":{"role":"model",` +
		`"parts":[{"functionCall":{"name":"get_time","args":null}}]},"finishReason":"STOP"}],` +
		`"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":3,"totalTokenCount":8}}`

	resp, err := DecodeResponse([]byte(raw))
	if err != nil {
		t.Fatalf("non-stream DecodeResponse: %v", err)
	}
	if len(resp.Content) != 1 || resp.Content[0].ToolUse == nil {
		t.Fatalf("expected 1 tool block, got %+v", resp.Content)
	}
	if in := resp.Content[0].ToolUse.Input; in == "null" || strings.Contains(in, "_modelsurge_raw_args") {
		t.Errorf("non-stream args:null became literal input %q", in)
	}

	d := newStreamDecoder()
	evs, err := d.Feed("", raw)
	if err != nil {
		t.Fatalf("stream Feed: %v", err)
	}
	evs = append(evs, d.Finish()...)
	var agg ir.Aggregator
	for _, e := range evs {
		agg.Add(e)
	}
	sresp := agg.Response()
	var tool *ir.ToolUse
	for i := range sresp.Content {
		if sresp.Content[i].Type == ir.BlockToolUse {
			tool = sresp.Content[i].ToolUse
		}
	}
	if tool == nil {
		t.Fatal("stream produced no tool block")
	}
	if tool.Input == "null" || strings.Contains(tool.Input, "_modelsurge_raw_args") {
		t.Errorf("stream args:null became literal input %q", tool.Input)
	}
}
