package transformer_test

import (
	"encoding/base64"
	"encoding/json"
	"testing"

	transformer "github.com/aceaura/model-surge-transformer/backend"
	"github.com/aceaura/model-surge-transformer/backend/codec"
)

type geminiFC struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type geminiFR struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func decodeGeminiContents(t *testing.T, body []byte) []struct {
	Role  string `json:"role"`
	Parts []struct {
		ThoughtSignature string    `json:"thoughtSignature"`
		FunctionCall     *geminiFC `json:"functionCall"`
		FunctionResponse *geminiFR `json:"functionResponse"`
	} `json:"parts"`
} {
	t.Helper()
	var wire struct {
		Contents []struct {
			Role  string `json:"role"`
			Parts []struct {
				ThoughtSignature string    `json:"thoughtSignature"`
				FunctionCall     *geminiFC `json:"functionCall"`
				FunctionResponse *geminiFR `json:"functionResponse"`
			} `json:"parts"`
		} `json:"contents"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		t.Fatalf("unmarshal gemini body: %v", err)
	}
	return wire.Contents
}

// TestChatToGeminiThoughtSignatureBridge 端到端验证 R4 规则 11/12：
// Chat Completions 客户端（LiteLLM / Google OpenAI 兼容层）带来的 Gemini
// thoughtSignature 经 IR 桥接到 Gemini 出站时挂回原 functionCall part 自身，
// 兄弟并行 call 不强塞占位签名，id 与 functionResponse 的 __thought__ 后缀剥净，
// 且 functionResponse.name 经清洗后的 ID 正确映射回真实工具名，Strict 不报错。
func TestChatToGeminiThoughtSignatureBridge(t *testing.T) {
	sig := base64.StdEncoding.EncodeToString([]byte("gemini3-real-thought-signature-blob"))

	t.Run("id __thought__ suffix only on first parallel call", func(t *testing.T) {
		reqBody := `{"model":"gemini-3-pro","messages":[` +
			`{"role":"user","content":"compare weather in SH and BJ"},` +
			`{"role":"assistant","tool_calls":[` +
			`{"id":"callsh01__thought__` + sig + `","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"SH\"}"}},` +
			`{"id":"callbj02","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"BJ\"}"}}` +
			`]},` +
			`{"role":"tool","tool_call_id":"callsh01__thought__` + sig + `","content":"sunny"},` +
			`{"role":"tool","tool_call_id":"callbj02","content":"cloudy"}` +
			`]}`

		tr, err := transformer.New(transformer.WithStrict(true))
		if err != nil {
			t.Fatal(err)
		}
		dec, err := tr.DecodeRequest("chat_completions", []byte(reqBody))
		if err != nil {
			t.Fatalf("DecodeRequest: %v", err)
		}
		enc, err := tr.EncodeRequestFrom("chat_completions", dec.Request, transformer.Target{
			Protocol: codec.ProtocolGemini, NativeModel: "gemini-3-pro",
		})
		if err != nil {
			t.Fatalf("Strict bridge EncodeRequestFrom rejected thoughtSignature roundtrip: %v", err)
		}

		contents := decodeGeminiContents(t, enc.Body)
		var fcOrder []int
		var frOrder []int
		var fcSigs []string
		var fcIDs []string
		var frs []geminiFR
		idx := 0
		for _, c := range contents {
			for _, p := range c.Parts {
				if p.FunctionCall != nil {
					fcOrder = append(fcOrder, idx)
					fcSigs = append(fcSigs, p.ThoughtSignature)
					fcIDs = append(fcIDs, p.FunctionCall.ID)
				}
				if p.FunctionResponse != nil {
					frOrder = append(frOrder, idx)
					frs = append(frs, *p.FunctionResponse)
				}
				idx++
			}
		}
		if len(fcIDs) != 2 || len(frs) != 2 {
			t.Fatalf("expected 2 FC and 2 FR, got fc=%v fr=%+v", fcIDs, frs)
		}
		if fcIDs[0] != "callsh01" || fcIDs[1] != "callbj02" {
			t.Fatalf("functionCall ids not cleaned: %v", fcIDs)
		}
		if fcSigs[0] != sig || fcSigs[1] != "" {
			t.Fatalf("expected first FC signed and sibling unsigned, got %q", fcSigs)
		}
		if fcOrder[len(fcOrder)-1] >= frOrder[0] {
			t.Fatalf("parallel FCs must all precede FRs: fc=%v fr=%v", fcOrder, frOrder)
		}
		for _, fr := range frs {
			if fr.Name != "get_weather" {
				t.Fatalf("functionResponse name not resolved via cleaned id: %+v", fr)
			}
			if fr.ID != "callsh01" && fr.ID != "callbj02" {
				t.Fatalf("functionResponse id not cleaned: %+v", fr)
			}
		}
	})

	t.Run("vertex extra_content carrier", func(t *testing.T) {
		reqBody := `{"model":"gemini-3-pro","messages":[` +
			`{"role":"user","content":"hi"},` +
			`{"role":"assistant","tool_calls":[{"id":"callv1","type":"function","function":{"name":"ping","arguments":"{}"},` +
			`"extra_content":{"vertex":{"thought_signature":"` + sig + `"}}}]},` +
			`{"role":"tool","tool_call_id":"callv1","content":"pong"}` +
			`]}`

		tr, _ := transformer.New()
		dec, err := tr.DecodeRequest("chat_completions", []byte(reqBody))
		if err != nil {
			t.Fatal(err)
		}
		enc, err := tr.EncodeRequestFrom("chat_completions", dec.Request, transformer.Target{
			Protocol: codec.ProtocolGemini, NativeModel: "gemini-3-pro",
		})
		if err != nil {
			t.Fatal(err)
		}
		contents := decodeGeminiContents(t, enc.Body)
		found := false
		for _, c := range contents {
			for _, p := range c.Parts {
				if p.FunctionCall != nil && p.FunctionCall.ID == "callv1" {
					found = true
					if p.ThoughtSignature != sig {
						t.Fatalf("vertex thoughtSignature not replayed: got %q", p.ThoughtSignature)
					}
				}
			}
		}
		if !found {
			t.Fatal("functionCall callv1 missing in gemini body")
		}
	})
}
