package gemini

import (
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func assertFCMessageRole(t *testing.T, req *ir.Request, want ir.Role) {
	t.Helper()
	found := false
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.Type == ir.BlockToolUse {
				found = true
				if m.Role != want {
					t.Errorf("message carrying functionCall %s has role %q, want %q (all roles: %v)", b.ToolUse.ID, m.Role, want, msgRoles(req))
				}
			}
		}
	}
	if !found {
		t.Errorf("no functionCall block found in decoded messages (roles=%v)", msgRoles(req))
	}
}

func msgRoles(req *ir.Request) []string {
	out := make([]string, 0, len(req.Messages))
	for _, m := range req.Messages {
		out = append(out, string(m.Role))
	}
	return out
}

func TestGeminiInboundBlankRoleFunctionCallDecodesAsAssistant(t *testing.T) {
	body := []byte(`{"model":"gemini-3-pro-preview","tools":[{"functionDeclarations":[{"name":"f"}]}],"contents":[{"role":"user","parts":[{"text":"please call f"}]},{"parts":[{"functionCall":{"id":"fc1","name":"f","args":{"x":1}}}]},{"role":"user","parts":[{"functionResponse":{"id":"fc1","name":"f","response":{"output":"ok"}}}]}]}`)
	req, err := (inboundCodec{}).DecodeRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	assertFCMessageRole(t, req, ir.RoleAssistant)
}

func TestGeminiInboundUserRolePureFunctionCallPromotedToAssistant(t *testing.T) {
	body := []byte(`{"model":"gemini-3-pro-preview","tools":[{"functionDeclarations":[{"name":"f"}]}],"contents":[{"role":"user","parts":[{"text":"please call f"}]},{"role":"user","parts":[{"functionCall":{"id":"fc1","name":"f","args":{"x":1}}}]},{"role":"user","parts":[{"functionResponse":{"id":"fc1","name":"f","response":{"output":"ok"}}}]}]}`)
	req, err := (inboundCodec{}).DecodeRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	assertFCMessageRole(t, req, ir.RoleAssistant)
}
