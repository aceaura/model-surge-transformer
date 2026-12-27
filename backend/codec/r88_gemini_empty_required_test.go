package codec_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/codec/schemadialect"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func TestR88GeminiToolEmptyRequiredStrippedLosslessly(t *testing.T) {
	out, ok := codec.Outbound(codec.ProtocolGemini)
	if !ok {
		t.Fatal("no gemini outbound")
	}
	schema := `{"type":"object","required":[],"properties":{"q":{"type":"string"},"sub":{"type":"object","required":[],"properties":{"a":{"type":"string"}}},"keep":{"type":"object","required":["k"],"properties":{"k":{"type":"string"}}}}}`
	req := &ir.Request{
		Model:    "gemini-2.5-flash",
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
		Tools:    []ir.Tool{{Name: "lookup", Schema: schema}},
	}
	b, notes, err := out.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := out.EncodeRequest(req)
	if err != nil || !bytes.Equal(plain, b) {
		t.Fatalf("EncodeRequest and EncodeRequestLossy differ: err=%v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	tools := m["tools"].([]any)
	decl := tools[0].(map[string]any)["functionDeclarations"].([]any)[0].(map[string]any)
	paramsRaw, err := json.Marshal(decl["parameters"])
	if err != nil || decl["parameters"] == nil {
		t.Fatalf("expected OpenAPI parameters object, got %v (decl=%v)", decl["parameters"], decl)
	}
	var params map[string]any
	if err := json.Unmarshal(paramsRaw, &params); err != nil {
		t.Fatal(err)
	}
	if _, has := params["required"]; has {
		t.Errorf("root empty required survived: %s", paramsRaw)
	}
	props := params["properties"].(map[string]any)
	if _, has := props["sub"].(map[string]any)["required"]; has {
		t.Errorf("nested empty required survived: %s", paramsRaw)
	}
	keepReq, ok := props["keep"].(map[string]any)["required"].([]any)
	if !ok || len(keepReq) != 1 || keepReq[0] != "k" {
		t.Errorf("non-empty required must be preserved: %s", paramsRaw)
	}
	// required: [] 空集等价于省略，不应报「丢约束」注记。
	if strings.Contains(strings.Join(notes, "\n"), "dropped tool schema") {
		t.Errorf("empty required removal is lossless, must not report dropped tool schema: %v", notes)
	}
	// 调用方 IR 原 schema 不变。
	if req.Tools[0].Schema != schema {
		t.Errorf("caller tool schema mutated")
	}
}

func TestR88SchemadialectDropEmptyRequiredByteIdentityWhenClean(t *testing.T) {
	d := schemadialect.Dialect{DropEmptyRequired: true}
	clean := `{"type":"object","properties":{"a":{"type":"string"}},"required":["a"]}`
	res, err := schemadialect.Normalize([]byte(clean), d)
	if err != nil {
		t.Fatal(err)
	}
	if res.Changed || !bytes.Equal(res.Out, []byte(clean)) || len(res.DroppedKeys) != 0 {
		t.Errorf("clean schema should be byte-identical and unchanged: %+v", res)
	}
	dirty := `{"type":"object","required":[],"properties":{"x":{"type":"object","required":[]}}}`
	res2, err := schemadialect.Normalize([]byte(dirty), d)
	if err != nil {
		t.Fatal(err)
	}
	if !res2.Changed || strings.Contains(string(res2.Out), `"required"`) || len(res2.DroppedKeys) != 0 {
		t.Errorf("empty required should be removed without DroppedKeys: %+v", res2)
	}
}
