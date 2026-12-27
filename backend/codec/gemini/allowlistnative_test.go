package gemini

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func toolsOf(names ...string) []wireTools {
	decls := make([]wireFunctionDecl, 0, len(names))
	for _, n := range names {
		decls = append(decls, wireFunctionDecl{Name: n})
	}
	return []wireTools{{FunctionDeclarations: decls}}
}

// TestEncodeToolConfigAllowedNames 覆盖 R6-R7：Any 白名单写原生
// allowedFunctionNames（只含存活声明名、去重），Auto 绝不写原生槽。
func TestEncodeToolConfigAllowedNames(t *testing.T) {
	// 1. Any + AllowedTools + 存活声明 -> mode=ANY + allowedFunctionNames=["a","b"]
	tc1 := encodeToolConfig(&ir.ToolChoice{Mode: ir.ToolChoiceAny, AllowedTools: []string{"a", "b"}}, toolsOf("a", "b", "c"))
	if tc1 == nil || tc1.FunctionCallingConfig.Mode != "ANY" {
		t.Fatalf("case1 mode wrong: %+v", tc1)
	}
	if got := strings.Join(tc1.FunctionCallingConfig.AllowedFunctionNames, ","); got != "a,b" {
		t.Errorf("case1 AllowedFunctionNames=%v, want [a b]", tc1.FunctionCallingConfig.AllowedFunctionNames)
	}

	// 2. Any 含交集外残名与重复 -> 只写存活且去重后的名字
	tc2 := encodeToolConfig(&ir.ToolChoice{Mode: ir.ToolChoiceAny, AllowedTools: []string{"ghost", "a", "a"}}, toolsOf("a"))
	if got := strings.Join(tc2.FunctionCallingConfig.AllowedFunctionNames, ","); got != "a" {
		t.Errorf("case2 AllowedFunctionNames=%v, want [a]", tc2.FunctionCallingConfig.AllowedFunctionNames)
	}

	// 3. Auto + AllowedTools -> mode=AUTO 且 JSON 中无 allowedFunctionNames
	tc3 := encodeToolConfig(&ir.ToolChoice{Mode: ir.ToolChoiceAuto, AllowedTools: []string{"a"}}, toolsOf("a"))
	b3, _ := json.Marshal(tc3)
	if tc3.FunctionCallingConfig.Mode != "AUTO" || strings.Contains(string(b3), "allowedFunctionNames") {
		t.Errorf("case3 AUTO 不得写 allowedFunctionNames: %s", string(b3))
	}

	// 4. Mode=Tool 仍写 ANY + 单名
	tc4 := encodeToolConfig(&ir.ToolChoice{Mode: ir.ToolChoiceTool, Name: "f"}, toolsOf("f"))
	if tc4.FunctionCallingConfig.Mode != "ANY" || len(tc4.FunctionCallingConfig.AllowedFunctionNames) != 1 {
		t.Errorf("case4 wrong: %+v", tc4)
	}

	// 5. None 不写 allowedFunctionNames
	tc5 := encodeToolConfig(&ir.ToolChoice{Mode: ir.ToolChoiceNone, AllowedTools: []string{"a"}}, toolsOf("a"))
	b5, _ := json.Marshal(tc5)
	if tc5.FunctionCallingConfig.Mode != "NONE" || strings.Contains(string(b5), "allowedFunctionNames") {
		t.Errorf("case5 NONE 不得写 allowedFunctionNames: %s", string(b5))
	}
}

// TestGeminiAllowlistRoundTripNative 端到端：Gemini 入站 ANY+白名单 -> 跨 Chat ->
// 回 Gemini 出站，以及同族往返保持 mode=ANY + 原生白名单且工具收窄一致。
func TestGeminiAllowlistRoundTripNative(t *testing.T) {
	src := []byte(`{"model":"gemini-x","contents":[{"role":"user","parts":[{"text":"hi"}]}],` +
		`"tools":[{"functionDeclarations":[{"name":"a"},{"name":"b"},{"name":"c"}]}],` +
		`"toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":["a","b"]}}}`)
	inReq, err := DecodeRequest(src)
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	oc := outboundCodec{}
	body, err := oc.EncodeRequest(inReq)
	if err != nil {
		t.Fatalf("EncodeRequest: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	fcc := m["toolConfig"].(map[string]any)["functionCallingConfig"].(map[string]any)
	if fcc["mode"] != "ANY" {
		t.Errorf("mode=%v, want ANY", fcc["mode"])
	}
	afn, _ := fcc["allowedFunctionNames"].([]any)
	if len(afn) != 2 {
		t.Errorf("allowedFunctionNames=%v, want 2 items", fcc["allowedFunctionNames"])
	}
	tools := m["tools"].([]any)[0].(map[string]any)["functionDeclarations"].([]any)
	if len(tools) != 2 {
		t.Errorf("tools 应收窄为 2 个，实得 %d", len(tools))
	}
}
