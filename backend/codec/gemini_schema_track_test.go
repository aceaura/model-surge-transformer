package codec_test

import (
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
)

func TestGeminiSupportsJSONSchemaTrack(t *testing.T) {
	cases := map[string]bool{
		"gemini-2.5-flash":        true,
		"gemini-2.5-pro":          true,
		"gemini-2.0-flash":        true,
		"gemini-3-pro-preview":    true,
		"google/gemini-2.5-flash": true,
		"GEMINI-2.5-PRO":          true,
		"gemini-1.5-pro":          false,
		"gemini-1.5-flash":        false,
		"gemini-1.0-pro":          false,
		"gemini-pro":              false,
		"gemini-flash":            false,
		"gemini-pro-latest":       false,
		"gemini-exp-1206":         false,
		"claude-3-5-sonnet":       false,
		"gpt-4o":                  false,
	}
	for m, want := range cases {
		if got := codec.GeminiSupportsJSONSchemaTrack(m); got != want {
			t.Errorf("GeminiSupportsJSONSchemaTrack(%q) = %v, want %v", m, got, want)
		}
	}
}

func TestGeminiSchemaMisfitDetection(t *testing.T) {
	const model = "gemini-2.5-flash"
	// additionalProperties / $schema 豁免，纯干净 strict object 留在 OpenAPI 槽
	cleanStrict := `{"type":"object","additionalProperties":false,"$schema":"http://json-schema.org/draft-07/schema#","properties":{"a":{"type":"string"}},"required":["a"]}`
	if codec.GeminiToolParametersMisfit(model, cleanStrict) {
		t.Fatal("clean strict object with additionalProperties must not misfit")
	}
	misfits := []string{
		`{"type":"object","$defs":{"X":{"type":"string"}},"properties":{"a":{"$ref":"#/$defs/X"}}}`,
		`{"type":"object","properties":{"kind":{"const":"a"}}}`,
		`{"type":"object","properties":{"n":{"type":["string","null"]}}}`,
		`{"type":"object","properties":{"e":{"type":"string","enum":["a",1]}}}`,
		`{"oneOf":[{"type":"object"},{"type":"object"}]}`,
		`{"anyOf":[{"type":"object","properties":{"a":{"const":"x"}}},{"type":"object","properties":{"b":{"type":"string"}}}]}`,
		`true`,
	}
	for _, s := range misfits {
		if !codec.GeminiToolParametersMisfit(model, s) {
			t.Errorf("expected tool param misfit for %s", s)
		}
	}
	if !codec.GeminiResponseSchemaMisfit(model, `{"type":"object","properties":{"a":{"$ref":"#/$defs/A"}},"$defs":{"A":{"type":"string"}}}`) {
		t.Fatal("response $ref should misfit on supported model")
	}
	// 不支持 JSON Schema 槽的模型一律不切轨
	for _, legacy := range []string{"gemini-1.5-pro", "gemini-pro", "gemini-exp-1206"} {
		if codec.GeminiToolParametersMisfit(legacy, misfits[0]) {
			t.Errorf("legacy model %s must not switch to parametersJsonSchema", legacy)
		}
		if codec.GeminiResponseSchemaMisfit(legacy, misfits[0]) {
			t.Errorf("legacy model %s must not switch to responseJsonSchema", legacy)
		}
	}
}
