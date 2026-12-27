package wireparam

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestApplySafeBlocksStructuralContainersByDefault(t *testing.T) {
	body := json.RawMessage(`{"model":"m","messages":[{"role":"user","content":"hi"}],"tools":[{"name":"f"}]}`)
	over := json.RawMessage(`{"messages":[{"role":"user","content":"evil"}],"tools":[],"system":"evil sys","temperature":0.2}`)
	out, notes, err := ApplySafe(body, nil, over, Policy{Protocol: "anthropic"})
	if err != nil {
		t.Fatalf("ApplySafe: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	msgs := got["messages"].([]any)[0].(map[string]any)
	if msgs["content"] != "hi" {
		t.Fatalf("messages was overridden: %s", out)
	}
	if len(got["tools"].([]any)) != 1 {
		t.Fatalf("tools was overridden: %s", out)
	}
	if _, exists := got["system"]; exists {
		t.Fatalf("system was injected: %s", out)
	}
	if got["temperature"] != 0.2 {
		t.Fatalf("legit R2 override lost: %s", out)
	}
	joined := strings.Join(notes, "|")
	for _, k := range []string{"messages", "tools", "system"} {
		if !strings.Contains(joined, "ignored override of "+k+":") {
			t.Fatalf("missing guard note for %s: %v", k, notes)
		}
	}

	// 显式开启 AllowStructuralOverride 后允许 R1 覆盖。
	out2, _, err := ApplySafe(body, nil, over, Policy{Protocol: "anthropic", AllowStructuralOverride: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out2), "evil") {
		t.Fatalf("AllowStructuralOverride=true did not allow structural override: %s", out2)
	}
}

func TestApplySafeDefaultsCannotInjectReservedOrStructural(t *testing.T) {
	body := json.RawMessage(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)
	out, notes, err := ApplySafe(body, json.RawMessage(`{"model":"other","stream":false,"alt":"sse","tools":[{"name":"bad"}],"temperature":0.4}`), nil, Policy{})
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if strings.Contains(s, `"stream"`) || strings.Contains(s, `"alt"`) || strings.Contains(s, `"tools"`) || strings.Contains(s, "other") {
		t.Fatalf("defaults injected reserved/structural keys: %s", s)
	}
	if !strings.Contains(s, `"temperature":0.4`) || len(notes) == 0 {
		t.Fatalf("safe default missing or notes absent: %s %v", s, notes)
	}
}

func TestApplySafeRestoresShapeValidValuesOnBudgetConflict(t *testing.T) {
	body := json.RawMessage(`{"model":"m","max_tokens":8192,"thinking":{"type":"enabled","budget_tokens":2048},"messages":[{"role":"user","content":"hi"}]}`)
	over := json.RawMessage(`{"max_tokens":100,"thinking":{"type":"enabled","budget_tokens":99999}}`)
	out, notes, err := ApplySafe(body, nil, over, Policy{Protocol: "anthropic", MinThinkingBudget: 1024})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	mt := got["max_tokens"].(float64)
	bud := got["thinking"].(map[string]any)["budget_tokens"].(float64)
	if mt != 8192 || bud != 2048 || bud >= mt {
		t.Fatalf("expected rollback to valid base, got max=%v budget=%v", mt, bud)
	}
	hasLoss := false
	for _, n := range notes {
		if strings.HasPrefix(n, "dropped ") {
			hasLoss = true
		}
	}
	if !hasLoss {
		t.Fatalf("expected loss note for rolled-back override, got %v", notes)
	}
}
