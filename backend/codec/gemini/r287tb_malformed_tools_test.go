package gemini

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

const r287tbMalformedNotesObject = "skipped malformed gemini tool declaration: entry is not a JSON object"
const r287tbMalformedNotesArray = "skipped malformed gemini functionDeclarations: expected an array of function declarations"
const r287tbMalformedNotesElem = "skipped 1 malformed gemini functionDeclarations entry(s): expected declaration objects with string fields"

func r287tbToolNames(req *ir.Request) []string {
	var out []string
	for _, t := range req.Tools {
		out = append(out, t.Name)
	}
	return out
}

func r287tbEqualStrings(got []string, want ...string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func r287tbNoteExists(notes []string, want string) bool {
	for _, n := range notes {
		if n == want {
			return true
		}
	}
	return false
}

func r287tbAnyNoteHas(notes []string, sub string) bool {
	for _, n := range notes {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

func TestR287TBMalformedFunctionDeclarationsReported(t *testing.T) {
	body1 := `{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[` +
		`{"functionDeclarations":"not-an-array"},` +
		`{"functionDeclarations":[{"name":"good_tool","description":"ok","parameters":{"type":"OBJECT"}}]}]}`
	req1, err := DecodeRequest([]byte(body1))
	if err != nil {
		t.Fatalf("DecodeRequest body1: %v", err)
	}
	if names := r287tbToolNames(req1); !r287tbEqualStrings(names, "good_tool") {
		t.Errorf("body1 tools = %v, want [good_tool]", names)
	}
	if !r287tbNoteExists(req1.DecodeNotes, r287tbMalformedNotesArray) {
		t.Errorf("body1 non-array functionDeclarations must produce note %q, got %v", r287tbMalformedNotesArray, req1.DecodeNotes)
	}

	body2 := `{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[` +
		`{"functionDeclarations":[{"name":"keep_me","description":"valid","parameters":{"type":"object"}},{"name":123}]}]}`
	req2, err := DecodeRequest([]byte(body2))
	if err != nil {
		t.Fatalf("DecodeRequest body2: %v", err)
	}
	if names := r287tbToolNames(req2); !r287tbEqualStrings(names, "keep_me") {
		t.Errorf("body2 must keep valid sibling declaration keep_me, got %v", names)
	}
	if !r287tbNoteExists(req2.DecodeNotes, r287tbMalformedNotesElem) {
		t.Errorf("body2 mixed malformed element must produce note %q, got %v", r287tbMalformedNotesElem, req2.DecodeNotes)
	}
}

func TestR287TBNonObjectToolEntryReported(t *testing.T) {
	body := `{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[` +
		`"not-an-object",null,{"functionDeclarations":[{"name":"real_fn","parameters":{"type":"object"}}]}]}`
	req, err := DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	if names := r287tbToolNames(req); !r287tbEqualStrings(names, "real_fn") {
		t.Errorf("tools = %v, want [real_fn]", names)
	}
	if !r287tbNoteExists(req.DecodeNotes, r287tbMalformedNotesObject) {
		t.Errorf("non-object/null tool entries must produce note %q, got %v", r287tbMalformedNotesObject, req.DecodeNotes)
	}
}

func TestR287TBPositiveControlTools(t *testing.T) {
	validOnly := `{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[` +
		`{"functionDeclarations":[{"name":"alpha","parameters":{"type":"object"}},{"name":"beta","parameters":{"type":"object"}}]}]}`
	req1, err := DecodeRequest([]byte(validOnly))
	if err != nil {
		t.Fatalf("DecodeRequest validOnly: %v", err)
	}
	if names := r287tbToolNames(req1); !r287tbEqualStrings(names, "alpha", "beta") {
		t.Errorf("validOnly tools = %v, want [alpha beta]", names)
	}
	if len(req1.DecodeNotes) != 0 {
		t.Errorf("validOnly DecodeNotes = %v, want none", req1.DecodeNotes)
	}

	nativeMix := `{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[` +
		`{"functionDeclarations":[{"name":"alpha","parameters":{"type":"object"}}]},{"googleSearch":{}}]}`
	req2, err := DecodeRequest([]byte(nativeMix))
	if err != nil {
		t.Fatalf("DecodeRequest nativeMix: %v", err)
	}
	wantNativeNote := "skipped native gemini tool declaration(s) googleSearch: IR carries only function declarations"
	if names := r287tbToolNames(req2); !r287tbEqualStrings(names, "alpha") {
		t.Errorf("nativeMix tools = %v, want [alpha]", names)
	}
	if len(req2.DecodeNotes) != 1 || req2.DecodeNotes[0] != wantNativeNote || r287tbAnyNoteHas(req2.DecodeNotes, "malformed") {
		t.Errorf("nativeMix DecodeNotes = %v, want only %q", req2.DecodeNotes, wantNativeNote)
	}
}
