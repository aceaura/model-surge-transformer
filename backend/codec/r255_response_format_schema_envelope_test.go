package codec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r250vbBaseReq(model string, rf *ir.ResponseFormat) *ir.Request {
	return &ir.Request{
		Model:          model,
		MaxTokens:      256,
		Messages:       []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
		ResponseFormat: rf,
	}
}

func r250vbLossy(t *testing.T, outProto string, req *ir.Request) (map[string]any, []string, error) {
	t.Helper()
	oc, _ := codec.Outbound(outProto)
	b, notes, err := oc.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		return nil, notes, err
	}
	var m map[string]any
	if uerr := json.Unmarshal(b, &m); uerr != nil {
		t.Fatalf("unmarshal body %s: %v", string(b), uerr)
	}
	return m, notes, nil
}

func r250vbAssertPlainJSON(t *testing.T, label, outProto string, m map[string]any, notes []string, encodeErr error) {
	t.Helper()
	if encodeErr != nil {
		t.Errorf("%s/%s: EncodeRequestLossy failed: %v", label, outProto, encodeErr)
		return
	}
	switch outProto {
	case codec.ProtocolChatCompletions:
		rf, _ := m["response_format"].(map[string]any)
		if rf == nil || rf["type"] != "json_object" {
			t.Errorf("%s/Chat: response_format = %v, want type=json_object", label, m["response_format"])
		}
	case codec.ProtocolResponses:
		txt, _ := m["text"].(map[string]any)
		f, _ := txt["format"].(map[string]any)
		if f == nil || f["type"] != "json_object" {
			t.Errorf("%s/Responses: text.format = %v, want type=json_object", label, txt)
		}
	case codec.ProtocolGemini:
		gc, _ := m["generationConfig"].(map[string]any)
		if gc == nil || gc["responseMimeType"] != "application/json" {
			t.Errorf("%s/Gemini: responseMimeType = %v, want application/json", label, gc)
		}
		if _, ok := gc["responseSchema"]; ok {
			t.Errorf("%s/Gemini: non-object responseSchema leaked: %v", label, gc["responseSchema"])
		}
		if _, ok := gc["responseJsonSchema"]; ok {
			t.Errorf("%s/Gemini: non-object responseJsonSchema leaked: %v", label, gc["responseJsonSchema"])
		}
	}
	joined := strings.Join(notes, " | ")
	if !strings.Contains(joined, "replaced response_format schema") {
		t.Errorf("%s/%s: missing explicit schema downgrade loss note: %v", label, outProto, notes)
	}
}

func TestR250VBSchemaEnvelopeNonObjectOpenAIFallsBack(t *testing.T) {
	for _, s := range []string{"true", "false", "123", `"foo"`, "[1,2]", "null"} {
		for _, out := range []string{codec.ProtocolChatCompletions, codec.ProtocolResponses} {
			req := r250vbBaseReq("gpt-4o", &ir.ResponseFormat{Kind: ir.ResponseFormatSchema, Name: "n", Schema: s})
			m, notes, err := r250vbLossy(t, out, req)
			r250vbAssertPlainJSON(t, s, out, m, notes, err)
		}
	}
}

func TestR250VBSchemaEnvelopeInvalidJSONOpenAIFallsBack(t *testing.T) {
	for _, s := range []string{"{bad", "not json"} {
		for _, out := range []string{codec.ProtocolChatCompletions, codec.ProtocolResponses} {
			req := r250vbBaseReq("gpt-4o", &ir.ResponseFormat{Kind: ir.ResponseFormatSchema, Name: "n", Schema: s})
			m, notes, err := r250vbLossy(t, out, req)
			r250vbAssertPlainJSON(t, s, out, m, notes, err)
		}
	}
}

func TestR250VBSchemaEnvelopeGeminiNonObjectFallsBack(t *testing.T) {
	for _, s := range []string{"true", "123", `"foo"`, "[1,2]", "null", "{bad"} {
		req := r250vbBaseReq("gemini-2.5-flash", &ir.ResponseFormat{Kind: ir.ResponseFormatSchema, Schema: s})
		m, notes, err := r250vbLossy(t, codec.ProtocolGemini, req)
		r250vbAssertPlainJSON(t, s, codec.ProtocolGemini, m, notes, err)
	}
}

func TestR250VBSchemaEnvelopeObjectAndInboundPositive(t *testing.T) {
	const validObj = `{"type":"object","properties":{"city":{"type":"string"}},"required":["city"]}`
	// Valid object schema still emitted as json_schema on Chat/Responses and schema format on Anthropic.
	for _, out := range []string{codec.ProtocolChatCompletions, codec.ProtocolResponses, codec.ProtocolAnthropic, codec.ProtocolGemini} {
		model := "gpt-4o"
		if out == codec.ProtocolAnthropic {
			model = "claude-sonnet-4-5"
		} else if out == codec.ProtocolGemini {
			model = "gemini-2.5-flash"
		}
		req := r250vbBaseReq(model, &ir.ResponseFormat{Kind: ir.ResponseFormatSchema, Name: "n", Schema: validObj})
		m, notes, err := r250vbLossy(t, out, req)
		if err != nil {
			t.Fatalf("Positive %s: unexpected error %v", out, err)
		}
		if strings.Contains(strings.Join(notes, " | "), "replaced response_format schema") {
			t.Errorf("Positive %s: valid object schema must not emit object-envelope downgrade note: %v", out, notes)
		}
		switch out {
		case codec.ProtocolChatCompletions:
			js := m["response_format"].(map[string]any)["json_schema"].(map[string]any)
			if _, ok := js["schema"].(map[string]any); !ok {
				t.Errorf("Positive Chat schema not object: %v", js["schema"])
			}
		case codec.ProtocolResponses:
			js := m["text"].(map[string]any)["format"].(map[string]any)
			if _, ok := js["schema"].(map[string]any); !ok {
				t.Errorf("Positive Responses schema not object: %v", js["schema"])
			}
		case codec.ProtocolAnthropic:
			f := m["output_config"].(map[string]any)["format"].(map[string]any)
			if _, ok := f["schema"].(map[string]any); !ok {
				t.Errorf("Positive Anthropic schema not object: %v", f["schema"])
			}
		case codec.ProtocolGemini:
			gc := m["generationConfig"].(map[string]any)
			if _, ok := gc["responseSchema"].(map[string]any); !ok {
				t.Errorf("Positive Gemini responseSchema not object: %v", gc)
			}
		}
	}
	// Empty Schema string still keeps pre-existing Chat json_object fallback.
	req := r250vbBaseReq("gpt-4o", &ir.ResponseFormat{Kind: ir.ResponseFormatSchema, Name: "n", Schema: ""})
	m, _, err := r250vbLossy(t, codec.ProtocolChatCompletions, req)
	if err != nil || m["response_format"].(map[string]any)["type"] != "json_object" {
		t.Fatalf("Positive empty-schema fallback changed: %v %v", m, err)
	}
}
