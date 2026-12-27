package codec_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/anthropic"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/chatcompletions"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/gemini"
	_ "github.com/aceaura/model-surge-transformer/backend/codec/responses"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

func r248uaMetadataRequest(m map[string]string) *ir.Request {
	return &ir.Request{
		Model:     "gpt-4.1",
		MaxTokens: 64,
		Messages: []ir.Message{{
			Role:    ir.RoleUser,
			Content: []ir.Block{{Type: ir.BlockText, Text: "ping"}},
		}},
		ClientMetadata: m,
	}
}

func r248uaEncodeMetadata(t *testing.T, proto string, req *ir.Request) ([]byte, []string) {
	t.Helper()
	oc, ok := codec.Outbound(proto)
	if !ok {
		t.Fatalf("outbound %q missing", proto)
	}
	lo, ok := oc.(codec.LossyEncoder)
	if !ok {
		t.Fatalf("%s does not implement LossyEncoder", proto)
	}
	body, notes, err := lo.EncodeRequestLossy(req)
	if err != nil {
		t.Fatalf("%s EncodeRequestLossy: %v", proto, err)
	}
	plain, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("%s EncodeRequest: %v", proto, err)
	}
	if !bytes.Equal(plain, body) {
		t.Fatalf("%s: EncodeRequest and EncodeRequestLossy differ:\n%s\n%s", proto, plain, body)
	}
	return body, notes
}

func r248uaBodyMetadata(t *testing.T, body []byte) map[string]string {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("unmarshal body: %v", err)
	}
	raw, ok := m["metadata"]
	if !ok {
		return nil
	}
	var got map[string]string
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("metadata is not a string map: %v (%s)", err, raw)
	}
	return got
}

func r248uaAssertBoundedMetadata(t *testing.T, proto string, req *ir.Request) {
	t.Helper()
	inputLen := len(req.ClientMetadata)
	body, notes := r248uaEncodeMetadata(t, proto, req)
	got := r248uaBodyMetadata(t, body)
	if len(got) != 16 {
		t.Fatalf("%s: metadata key count = %d, want 16: %s", proto, len(got), body)
	}
	for k, v := range got {
		if len(k) == 0 || len(k) > 64 {
			t.Errorf("%s: invalid metadata key length %d", proto, len(k))
		}
		if len(v) > 512 {
			t.Errorf("%s: metadata value %q exceeds 512 bytes (%d)", proto, k, len(v))
		}
	}
	joined := strings.Join(notes, "\n")
	if !strings.Contains(joined, "dropped") || !strings.Contains(joined, "metadata") {
		t.Errorf("%s: expected dropped metadata loss note, got %v", proto, notes)
	}
	if len(req.ClientMetadata) != inputLen {
		t.Errorf("%s: caller ClientMetadata was mutated: %d -> %d", proto, inputLen, len(req.ClientMetadata))
	}
}

func TestR248UAChatMetadataBounds(t *testing.T) {
	m := map[string]string{
		"a_trace":               "trace-1",
		"b_tenant":              "tenant-a",
		"oversized_value":       strings.Repeat("v", 513),
		strings.Repeat("k", 65): "too-long-key",
	}
	for i := 0; i < 20; i++ {
		m[strings.Join([]string{"k_extra", string(rune('a' + i))}, "_")] = "val"
	}
	req := r248uaMetadataRequest(m)
	body, _ := r248uaEncodeMetadata(t, codec.ProtocolChatCompletions, req)
	got := r248uaBodyMetadata(t, body)
	r248uaAssertBoundedMetadata(t, codec.ProtocolChatCompletions, req)
	if _, ok := got[strings.Repeat("k", 65)]; ok {
		t.Errorf("chat: 65-byte metadata key survived: %s", body)
	}
	if _, ok := got["oversized_value"]; ok {
		t.Errorf("chat: 513-byte metadata value survived: %s", body)
	}
	if got["a_trace"] != "trace-1" || got["b_tenant"] != "tenant-a" {
		t.Errorf("chat: small valid entries should survive: %v", got)
	}
}

func TestR248UAResponsesMetadataBounds(t *testing.T) {
	m := map[string]string{
		"a_trace":         "trace-2",
		"b_tenant":        "tenant-b",
		"oversized_value": strings.Repeat("v", 513),
	}
	for i := 0; i < 20; i++ {
		m["k_extra_"+string(rune('a'+i))] = "val"
	}
	req := r248uaMetadataRequest(m)
	r248uaAssertBoundedMetadata(t, codec.ProtocolResponses, req)
	body, _ := r248uaEncodeMetadata(t, codec.ProtocolResponses, req)
	got := r248uaBodyMetadata(t, body)
	if got["a_trace"] != "trace-2" || got["b_tenant"] != "tenant-b" {
		t.Errorf("responses: small valid entries should survive: %v", got)
	}
}

func r248uaBoundaryMetadata() map[string]string {
	m := make(map[string]string, 16)
	for i := 0; i < 16; i++ {
		key := "key_" + string(rune('a'+i)) + strings.Repeat("k", 59)
		val := strings.Repeat("v", 512)
		m[key] = val
	}
	return m
}

func r248uaAssertMetadataUnchanged(t *testing.T, proto string, req *ir.Request) {
	t.Helper()
	body, notes := r248uaEncodeMetadata(t, proto, req)
	got := r248uaBodyMetadata(t, body)
	if len(got) != 16 {
		t.Fatalf("%s: boundary metadata count = %d, want 16: %s", proto, len(got), body)
	}
	for k, v := range req.ClientMetadata {
		if gv, ok := got[k]; !ok || gv != v {
			t.Errorf("%s: entry %q changed or dropped", proto, k)
		}
	}
	for _, n := range notes {
		if strings.Contains(n, "metadata") {
			t.Errorf("%s: unexpected metadata note for in-bounds metadata: %s", proto, n)
		}
	}
}

func TestR248UAPositiveChatMetadataWithinBounds(t *testing.T) {
	r248uaAssertMetadataUnchanged(t, codec.ProtocolChatCompletions, r248uaMetadataRequest(r248uaBoundaryMetadata()))
}

func TestR248UAPositiveResponsesMetadataWithinBounds(t *testing.T) {
	r248uaAssertMetadataUnchanged(t, codec.ProtocolResponses, r248uaMetadataRequest(r248uaBoundaryMetadata()))
}
