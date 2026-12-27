package gemini_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
)

func r241rbEncodeGemini(t *testing.T, body string) (map[string]any, []string) {
	t.Helper()
	in, ok := codec.Inbound(codec.ProtocolGemini)
	if !ok {
		t.Fatalf("inbound not registered")
	}
	out, ok := codec.Outbound(codec.ProtocolGemini)
	if !ok {
		t.Fatalf("outbound not registered")
	}
	req, err := in.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	lossy, lok := out.(codec.LossyEncoder)
	if !lok {
		t.Fatalf("gemini outbound missing LossyEncoder")
	}
	raw, notes, err := lossy.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal encoded: %v", err)
	}
	return doc, append(notes, codec.DescribeLossy(req, codec.ProtocolGemini, out.Caps())...)
}

func r241rbFirstUserParts(t *testing.T, doc map[string]any) []map[string]any {
	t.Helper()
	contents, ok := doc["contents"].([]any)
	if !ok || len(contents) == 0 {
		t.Fatalf("missing contents in %v", doc)
	}
	c0, _ := contents[0].(map[string]any)
	rawParts, _ := c0["parts"].([]any)
	var parts []map[string]any
	for _, p := range rawParts {
		if m, ok := p.(map[string]any); ok {
			parts = append(parts, m)
		}
	}
	return parts
}

func r241rbHasMediaDowngradeNote(notes []string) bool {
	for _, n := range notes {
		if strings.Contains(n, "unsupported media type") || strings.Contains(n, "downgraded to text") {
			return true
		}
	}
	return false
}

func TestR241RAFileDataFilesAPIRoundTripOmittedMIME(t *testing.T) {
	const uri = "https://generativelanguage.googleapis.com/v1beta/files/wx9kLm2pQ7ab"
	body := `{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"fileData":{"fileUri":"` + uri + `"}},{"text":"summarize the file"}]}]}`
	doc, notes := r241rbEncodeGemini(t, body)
	parts := r241rbFirstUserParts(t, doc)
	var found map[string]any
	for _, p := range parts {
		if fd, ok := p["fileData"].(map[string]any); ok {
			found = fd
		}
	}
	if found == nil {
		t.Fatalf("fileData part dropped from outgoing Gemini request: %v", parts)
	}
	if found["fileUri"] != uri {
		t.Fatalf("fileUri mismatch: %v", found["fileUri"])
	}
	if _, present := found["mimeType"]; present {
		t.Fatalf("mimeType must stay omitted when caller omitted it, got %v", found)
	}
	if r241rbHasMediaDowngradeNote(notes) {
		t.Fatalf("unexpected media downgrade notes: %v", notes)
	}
}

func TestR241RAFileDataFilesAPIDescribeLossyClean(t *testing.T) {
	const uri = "https://generativelanguage.googleapis.com/v1beta/files/Lm29pQ7xYz01"
	reqBody := `{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"fileData":{"fileUri":"` + uri + `"}}]}]}`
	in, _ := codec.Inbound(codec.ProtocolGemini)
	out, _ := codec.Outbound(codec.ProtocolGemini)
	req, err := in.DecodeRequest([]byte(reqBody))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	lossyNotes := codec.DescribeLossy(req, codec.ProtocolGemini, out.Caps())
	if r241rbHasMediaDowngradeNote(lossyNotes) {
		t.Fatalf("DescribeLossy falsely reports downgrade for Gemini Files API fileData: %v", lossyNotes)
	}
	lossy := out.(codec.LossyEncoder)
	_, encNotes, err := lossy.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("EncodeRequestLossy: %v", err)
	}
	for _, n := range encNotes {
		if strings.Contains(n, "unsupported media type") {
			t.Fatalf("EncodeRequestLossy reported unexpected downgrade note: %v", encNotes)
		}
	}
}

func TestR241RAFileDataExtensionlessFilesAPIWithDisplayName(t *testing.T) {
	const uri = "https://generativelanguage.googleapis.com/v1beta/files/Q7wX9zLm2pK4"
	body := `{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"fileData":{"fileUri":"` + uri + `","displayName":"report"}}]}]}`
	doc, notes := r241rbEncodeGemini(t, body)
	parts := r241rbFirstUserParts(t, doc)
	var fd map[string]any
	for _, p := range parts {
		if m, ok := p["fileData"].(map[string]any); ok {
			fd = m
		}
	}
	if fd == nil {
		t.Fatalf("displayName fileData downgraded to text: %v", parts)
	}
	if fd["displayName"] != "report" || fd["fileUri"] != uri {
		t.Fatalf("displayName/fileUri not preserved: %v", fd)
	}
	if r241rbHasMediaDowngradeNote(notes) {
		t.Fatalf("unexpected notes: %v", notes)
	}
}

func TestR241RAPositiveFileDataExplicitMIMEKept(t *testing.T) {
	const uri = "https://generativelanguage.googleapis.com/v1beta/files/abcPdf987"
	body := `{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"fileData":{"fileUri":"` + uri + `","mimeType":"application/pdf"}}]}]}`
	doc, notes := r241rbEncodeGemini(t, body)
	parts := r241rbFirstUserParts(t, doc)
	var fd map[string]any
	for _, p := range parts {
		if m, ok := p["fileData"].(map[string]any); ok {
			fd = m
		}
	}
	if fd == nil || fd["mimeType"] != "application/pdf" || fd["fileUri"] != uri {
		t.Fatalf("explicit mimeType fileData changed: %v", parts)
	}
	if r241rbHasMediaDowngradeNote(notes) {
		t.Fatalf("unexpected notes on explicit mime fileData: %v", notes)
	}
}

func TestR241RAPositiveExternalExtensionlessURLStillDowngraded(t *testing.T) {
	body := `{"model":"gemini-2.5-flash","contents":[{"role":"user","parts":[{"fileData":{"fileUri":"https://example.com/storage/blob-noext"}}]}]}`
	doc, notes := r241rbEncodeGemini(t, body)
	parts := r241rbFirstUserParts(t, doc)
	for _, p := range parts {
		if _, ok := p["fileData"]; ok {
			t.Fatalf("external extensionless URL without MIME must not emit MIME-less fileData: %v", parts)
		}
	}
	if !r241rbHasMediaDowngradeNote(notes) {
		t.Fatalf("expected media downgrade note for external extensionless URL: %v", notes)
	}
}
