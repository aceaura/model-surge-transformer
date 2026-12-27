package gemini

import (
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func collectGemToolResults(req *ir.Request) (map[string]string, map[string]bool) {
	results := map[string]string{}
	calls := map[string]bool{}
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.Type == ir.BlockToolUse && b.ToolUse != nil {
				calls[b.ToolUse.ID] = true
			}
			if b.Type == ir.BlockToolResult && b.ToolResult != nil {
				var s string
				for _, cb := range b.ToolResult.Content {
					s += cb.Text
				}
				results[b.ToolResult.ToolUseID] = s
			}
		}
	}
	return results, calls
}

func TestGeminiFunctionResponseGlobalIDBeatsNameFIFO_Swapped(t *testing.T) {
	body := []byte(`{"model":"gemini-3-pro-preview","tools":[{"functionDeclarations":[{"name":"f1"},{"name":"f2"}]}],"contents":[{"role":"user","parts":[{"text":"q"}]},{"role":"model","parts":[{"functionCall":{"id":"idA","name":"f1","args":{}}},{"functionCall":{"id":"idB","name":"f2","args":{}}}]},{"role":"user","parts":[{"functionResponse":{"id":"idB","name":"f1","response":{"output":"fromB"}}},{"functionResponse":{"id":"idA","name":"f2","response":{"output":"fromA"}}}]}]}`)
	req, err := (inboundCodec{}).DecodeRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	results, _ := collectGemToolResults(req)
	if results["idB"] != "fromB" || results["idA"] != "fromA" {
		t.Errorf("explicit global id must win over mismatched name bucket: got idA=%q idB=%q (full results=%v)", results["idA"], results["idB"], results)
	}
}

func TestGeminiFunctionResponseCrossNameSingleKeepsTargetCall(t *testing.T) {
	body := []byte(`{"model":"gemini-3-pro-preview","tools":[{"functionDeclarations":[{"name":"f1"},{"name":"f2"}]}],"contents":[{"role":"model","parts":[{"functionCall":{"id":"idA","name":"f1","args":{}}},{"functionCall":{"id":"idB","name":"f2","args":{}}}]},{"role":"user","parts":[{"functionResponse":{"id":"idB","name":"f1","response":{"output":"resB"}}}]}]}`)
	req, err := (inboundCodec{}).DecodeRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	results, calls := collectGemToolResults(req)
	if !calls["idB"] {
		t.Errorf("idB functionCall should not be dropped as unanswered when explicitly answered: calls=%v results=%v", calls, results)
	}
	if results["idB"] != "resB" || results["idA"] != "" {
		t.Errorf("resB belongs to idB, got idA=%q idB=%q", results["idA"], results["idB"])
	}
}
