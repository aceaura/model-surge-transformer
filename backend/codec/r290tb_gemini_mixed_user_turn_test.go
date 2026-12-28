package codec_test

import (
	"encoding/json"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
)

type r290tbWirePart struct {
	Text             string                 `json:"text"`
	FunctionResponse map[string]interface{} `json:"functionResponse"`
	FunctionCall     map[string]interface{} `json:"functionCall"`
}

type r290tbWireContent struct {
	Role  string           `json:"role"`
	Parts []r290tbWirePart `json:"parts"`
}

type r290tbGeminiReq struct {
	Contents []r290tbWireContent `json:"contents"`
}

func r290tbReencodeAnthropicToGemini(t *testing.T, body string) r290tbGeminiReq {
	t.Helper()
	ic, ok := codec.Inbound("anthropic")
	if !ok {
		t.Fatal("anthropic inbound missing")
	}
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("anthropic DecodeRequest: %v", err)
	}
	oc, ok := codec.Outbound("gemini")
	if !ok {
		t.Fatal("gemini outbound missing")
	}
	out, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("gemini EncodeRequest: %v", err)
	}
	var parsed r290tbGeminiReq
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("decode gemini wire output %s: %v", out, err)
	}
	return parsed
}

func r290tbAssertAlternatingRoles(t *testing.T, contents []r290tbWireContent) {
	t.Helper()
	for i := 1; i < len(contents); i++ {
		if contents[i].Role == contents[i-1].Role {
			t.Errorf("adjacent contents[%d] and contents[%d] share role %q (Gemini requires user/model alternation): %+v",
				i-1, i, contents[i].Role, contents)
		}
	}
}

func TestR290TBMixedToolResultAndTextKeepsAlternatingRoles(t *testing.T) {
	src := `{"model":"gemini-2.5-pro","messages":[
      {"role":"user","content":"weather?"},
      {"role":"assistant","content":[{"type":"tool_use","id":"toolu_01WxYzAbCd","name":"get_weather","input":{"city":"SF"}}]},
      {"role":"user","content":[
        {"type":"tool_result","tool_use_id":"toolu_01WxYzAbCd","content":"sunny"},
        {"type":"text","text":"and also tell a joke"}
      ]}
    ]}`
	parsed := r290tbReencodeAnthropicToGemini(t, src)
	if len(parsed.Contents) != 3 {
		t.Fatalf("want 3 contents (user, model, user), got %d: %+v", len(parsed.Contents), parsed.Contents)
	}
	r290tbAssertAlternatingRoles(t, parsed.Contents)
}

func TestR290TBMixedToolResultAndTextInOneUserContent(t *testing.T) {
	src := `{"model":"gemini-2.5-pro","messages":[
      {"role":"user","content":"weather?"},
      {"role":"assistant","content":[{"type":"tool_use","id":"toolu_01WxYzAbCd","name":"get_weather","input":{"city":"SF"}}]},
      {"role":"user","content":[
        {"type":"tool_result","tool_use_id":"toolu_01WxYzAbCd","content":"sunny"},
        {"type":"text","text":"and also tell a joke"}
      ]}
    ]}`
	parsed := r290tbReencodeAnthropicToGemini(t, src)
	if len(parsed.Contents) != 3 {
		t.Fatalf("want 3 contents, got %d", len(parsed.Contents))
	}
	last := parsed.Contents[2]
	if last.Role != "user" {
		t.Fatalf("last content role = %q, want user", last.Role)
	}
	frCount, textVal := 0, ""
	for _, p := range last.Parts {
		if p.FunctionResponse != nil {
			frCount++
		}
		if p.Text != "" {
			textVal = p.Text
		}
	}
	if frCount != 1 {
		t.Fatalf("want 1 functionResponse in final user content, got %d", frCount)
	}
	if textVal != "and also tell a joke" {
		t.Fatalf("supplementary text missing from final user content, got %q in %+v", textVal, last.Parts)
	}
}

func TestR290TBPositivePureToolResultTurnUnchanged(t *testing.T) {
	src := `{"model":"gemini-2.5-pro","messages":[
      {"role":"user","content":"weather?"},
      {"role":"assistant","content":[{"type":"tool_use","id":"toolu_01WxYzAbCd","name":"get_weather","input":{"city":"SF"}}]},
      {"role":"user","content":[
        {"type":"tool_result","tool_use_id":"toolu_01WxYzAbCd","content":"sunny"}
      ]}
    ]}`
	parsed := r290tbReencodeAnthropicToGemini(t, src)
	if len(parsed.Contents) != 3 {
		t.Fatalf("want 3 contents, got %d", len(parsed.Contents))
	}
	r290tbAssertAlternatingRoles(t, parsed.Contents)
	last := parsed.Contents[2]
	if last.Role != "user" || len(last.Parts) != 1 || last.Parts[0].FunctionResponse == nil {
		t.Fatalf("expected single functionResponse part in final user content, got %+v", last)
	}
}
