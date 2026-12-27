package responses

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// 官方 ResponseFunctionToolCallParam 必填 call_id/name/arguments，
// ResponseCustomToolCallParam 必填 call_id/name/input。上游或跨族转换产生空
// CallID / 空 arguments 时 omitempty 不得把必填键删掉。
func TestRequestToolCallAlwaysWritesRequiredKeys(t *testing.T) {
	req := &ir.Request{
		Model: "gpt-4.1",
		Messages: []ir.Message{{
			Role: ir.RoleAssistant,
			Content: []ir.Block{
				{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "", Name: "f", Input: ""}},
				{Type: ir.BlockToolUse, ToolUse: &ir.ToolUse{ID: "", Name: "c", Kind: ir.ToolCustom, InputText: ""}},
			},
		}},
	}
	for _, enc := range []func(*ir.Request) ([]byte, error){
		EncodeRequest,
		func(r *ir.Request) ([]byte, error) {
			b, _, err := (outboundCodec{}).EncodeRequestLossy(r)
			return b, err
		},
	} {
		body, err := enc(req)
		if err != nil {
			t.Fatalf("EncodeRequest: %v", err)
		}
		var w struct {
			Input []map[string]any `json:"input"`
		}
		if err := json.Unmarshal(body, &w); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		var fc, cc map[string]any
		for _, it := range w.Input {
			if it["type"] == itemFunctionCall {
				fc = it
			}
			if it["type"] == itemCustomToolCall {
				cc = it
			}
		}
		if fc == nil || cc == nil {
			t.Fatalf("missing function_call or custom_tool_call items in %s", body)
		}
		for _, k := range []string{"call_id", "name", "arguments"} {
			if _, ok := fc[k]; !ok {
				t.Errorf("function_call missing required key %q: %s", k, body)
			}
		}
		for _, k := range []string{"call_id", "name", "input"} {
			if _, ok := cc[k]; !ok {
				t.Errorf("custom_tool_call missing required key %q: %s", k, body)
			}
		}
	}
}

// 健康 function_call 三键俱在时字节必须与未走 map 重排的 plain 序列化逐字一致。
func TestRequestFunctionCallHealthyBytesUnchanged(t *testing.T) {
	it := wireItem{Type: itemFunctionCall, CallID: "call_1", Name: "f", Arguments: "{}"}
	got, err := json.Marshal(it)
	if err != nil {
		t.Fatal(err)
	}
	type plain wireItem
	want, err := json.Marshal(plain(it))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("healthy function_call bytes changed:\n got=%s\nwant=%s", got, want)
	}
}
