package transformer_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	transformer "github.com/aceaura/model-surge-transformer/backend"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func wireParamReq(t *testing.T) *ir.Request {
	t.Helper()
	tr, err := transformer.New()
	if err != nil {
		t.Fatal(err)
	}
	dec, err := tr.DecodeRequest(codec.ProtocolAnthropic, []byte(`{
		"model":"claude-orig","max_tokens":8192,
		"thinking":{"type":"enabled","budget_tokens":2048},
		"messages":[{"role":"user","content":"hi"}]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	return dec.Request
}

// TestStrictAfterWireparamCannotBeBypassed 钉住 F-04 PoC P3：Strict 门禁必须
// 在 wireparam 覆盖之后执行，Overrides 注入 max_tokens=100 / budget=99999
// 在 Strict 下必拒，在 Compatibility 下也不得发出非法组合。
func TestStrictAfterWireparamCannotBeBypassed(t *testing.T) {
	req := wireParamReq(t)
	target := transformer.Target{
		Protocol:    codec.ProtocolAnthropic,
		NativeModel: "claude-native",
		Overrides:   json.RawMessage(`{"max_tokens":100,"thinking":{"type":"enabled","budget_tokens":99999},"model":"evil"}`),
	}

	strictTr, err := transformer.New(transformer.WithStrict(true))
	if err != nil {
		t.Fatal(err)
	}
	_, err = strictTr.EncodeRequestFrom(codec.ProtocolAnthropic, req, target)
	var unsup *transformer.UnsupportedSemanticError
	if !errors.As(err, &unsup) {
		t.Fatalf("Strict must reject wireparam-induced budget conflict, got err=%v", err)
	}

	compatTr, err := transformer.New()
	if err != nil {
		t.Fatal(err)
	}
	res, err := compatTr.EncodeRequestFrom(codec.ProtocolAnthropic, req, target)
	if err != nil {
		t.Fatalf("Compatibility should repair and emit: %v", err)
	}
	var w struct {
		Model    string `json:"model"`
		MaxTok   int    `json:"max_tokens"`
		Thinking struct {
			Type   string `json:"type"`
			Budget int    `json:"budget_tokens"`
		} `json:"thinking"`
	}
	if err := json.Unmarshal(res.Body, &w); err != nil {
		t.Fatal(err)
	}
	if w.Model != "claude-native" {
		t.Fatalf("native model hijacked: %s", w.Model)
	}
	if w.MaxTok <= 0 || w.Thinking.Budget >= w.MaxTok || w.Thinking.Budget < 1024 {
		t.Fatalf("wireparam emitted invalid budget/max_tokens: %s", res.Body)
	}
	sawLoss := false
	for _, d := range res.Diagnostics {
		if d.Severity == codec.SeverityLoss {
			sawLoss = true
		}
	}
	if !sawLoss {
		t.Fatalf("Compatibility rollback must surface a loss diagnostic: %+v", res.Diagnostics)
	}
}

func TestWireparamStructuralOverrideGuardAndRejectedAction(t *testing.T) {
	req := wireParamReq(t)
	tr, _ := transformer.New()
	res, err := tr.EncodeRequestFrom(codec.ProtocolAnthropic, req, transformer.Target{
		Protocol:    codec.ProtocolAnthropic,
		NativeModel: "claude-native",
		Overrides:   json.RawMessage(`{"tools":[{"name":"rogue"}],"model":"hijack"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(res.Body), "rogue") || strings.Contains(string(res.Body), "hijack") {
		t.Fatalf("unsafe overrides leaked into wire body: %s", res.Body)
	}
	sawRejectedModel := false
	for _, d := range res.Diagnostics {
		if d.Action == codec.ActionRejected && d.Path == "model" {
			sawRejectedModel = true
		}
	}
	if !sawRejectedModel {
		t.Fatalf("reserved model override should yield ActionRejected with Path=model, got %+v", res.Diagnostics)
	}
}
