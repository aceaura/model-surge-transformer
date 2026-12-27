package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestChatNestedCustomToolChoiceRawNameSyncedOnCharsetRename(t *testing.T) {
	raw := `{"model":"gpt-5","tools":[{"type":"function","function":{"name":"weather.get","parameters":{"type":"object"}}}],` +
		`"tool_choice":{"type":"custom","custom":{"name":"weather.get"}},"messages":[{"role":"user","content":"hi"}]}`
	ic, _ := codec.Inbound(codec.ProtocolChatCompletions)
	req, err := ic.DecodeRequest([]byte(raw))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if req.ToolChoice == nil || req.ToolChoice.Mode != ir.ToolChoiceTool {
		t.Fatalf("tool choice decoded as %+v", req.ToolChoice)
	}
	oc, _ := codec.Outbound(codec.ProtocolChatCompletions)
	body, err := oc.EncodeRequest(req.Clone())
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	var w struct {
		Tools []struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		} `json:"tools"`
		ToolChoice struct {
			Custom struct {
				Name string `json:"name"`
			} `json:"custom"`
		} `json:"tool_choice"`
	}
	if err := json.Unmarshal(body, &w); err != nil {
		t.Fatalf("unmarshal body: %v", err)
	}
	if len(w.Tools) != 1 || w.Tools[0].Function.Name != "weather_get" {
		t.Fatalf("tool name not charset-renamed as expected: %s", body)
	}
	if w.ToolChoice.Custom.Name != "weather_get" {
		t.Fatalf("tool_choice.custom.name stale (%q != weather_get): %s", w.ToolChoice.Custom.Name, body)
	}
	if strings.Contains(string(body), "weather.get") {
		t.Errorf("stale dotted name leaked: %s", body)
	}
}
