package gemini_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func encodeWithModel(t *testing.T, model string, tools []ir.Tool, rf *ir.ResponseFormat) (map[string]any, []string) {
	t.Helper()
	req := &ir.Request{
		Model:          model,
		Messages:       []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}}}},
		Tools:          tools,
		ResponseFormat: rf,
	}
	oc, ok := codec.Outbound(gemini.Name)
	if !ok {
		t.Fatal("gemini outbound missing")
	}
	raw, notes, err := oc.(codec.LossyEncoder).EncodeRequestLossy(req)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m, notes
}

func geminiGenCfg(m map[string]any) map[string]any {
	gc, _ := m["generationConfig"].(map[string]any)
	if gc == nil {
		return map[string]any{}
	}
	return gc
}

func TestC1PreGemini3DropsJSONFormatWithToolsKeepsTools(t *testing.T) {
	tools := []ir.Tool{{Name: "get_weather", Schema: `{"type":"object","properties":{"city":{"type":"string"}}}`}}
	rf := &ir.ResponseFormat{Kind: ir.ResponseFormatSchema, Schema: `{"type":"object","properties":{"answer":{"type":"string"}}}`}

	for _, model := range []string{"gemini-2.5-flash", "gemini-2.5-pro", "gemini-1.5-pro"} {
		m, notes := encodeWithModel(t, model, tools, rf)
		gc := geminiGenCfg(m)
		if _, has := gc["responseSchema"]; has {
			t.Errorf("%s: responseSchema should be dropped, got %v", model, gc["responseSchema"])
		}
		if _, has := gc["responseMimeType"]; has {
			t.Errorf("%s: responseMimeType should be dropped, got %v", model, gc["responseMimeType"])
		}
		if m["tools"] == nil {
			t.Errorf("%s: function tools must be preserved", model)
		}
		found := false
		for _, n := range notes {
			if strings.Contains(n, "dropped response_format") && strings.Contains(n, model) {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: missing C1 loss note, notes=%v", model, notes)
		}
	}
}

func TestC1PlainJSONModeAlsoDroppedOnPreGemini3(t *testing.T) {
	tools := []ir.Tool{{Name: "f", Schema: `{"type":"object"}`}}
	m, notes := encodeWithModel(t, "gemini-2.5-flash", tools, &ir.ResponseFormat{Kind: ir.ResponseFormatJSON})
	gc := geminiGenCfg(m)
	if _, has := gc["responseMimeType"]; has {
		t.Errorf("plain JSON responseMimeType should be dropped on 2.5 with tools: %v", gc)
	}
	joined := strings.Join(notes, "\n")
	if !strings.Contains(joined, "dropped response_format") {
		t.Errorf("missing note for plain JSON drop: %v", notes)
	}
}

func TestC1Gemini3KeepsJSONFormatWithTools(t *testing.T) {
	tools := []ir.Tool{{Name: "get_weather", Schema: `{"type":"object","properties":{"city":{"type":"string"}}}`}}
	rf := &ir.ResponseFormat{Kind: ir.ResponseFormatSchema, Schema: `{"type":"object","properties":{"answer":{"type":"string"}}}`}
	for _, model := range []string{"gemini-3-pro-preview", "gemini-3.1-flash", "google/gemini-3-pro", "models/gemini-3-flash"} {
		m, notes := encodeWithModel(t, model, tools, rf)
		gc := geminiGenCfg(m)
		if gc["responseMimeType"] != "application/json" || gc["responseSchema"] == nil {
			t.Errorf("%s: expected responseSchema + mimeType on Gemini 3, got %v", model, gc)
		}
		for _, n := range notes {
			if strings.Contains(n, "cannot combine JSON response constraints") {
				t.Errorf("%s: unexpected C1 note %q", model, n)
			}
		}
	}
}

func TestC1NoToolsOnPreGemini3KeepsJSONFormat(t *testing.T) {
	rf := &ir.ResponseFormat{Kind: ir.ResponseFormatSchema, Schema: `{"type":"object","properties":{"answer":{"type":"string"}}}`}
	m, notes := encodeWithModel(t, "gemini-2.5-flash", nil, rf)
	gc := geminiGenCfg(m)
	if gc["responseMimeType"] != "application/json" || gc["responseSchema"] == nil {
		t.Errorf("no-tools request on 2.5 should keep responseSchema: %v", gc)
	}
	if strings.Contains(strings.Join(notes, "\n"), "cannot combine JSON response constraints") {
		t.Errorf("unexpected C1 note without tools: %v", notes)
	}
}
