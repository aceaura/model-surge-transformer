package codec_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/codec/schemadialect"
	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// TestBadFrameSkipEmitsLossDiagnostic 钉住 F-05e：BadFrameSkipNote 的
// "skipped ..." 前缀不得再被 default 分支洗成 rewritten+info。
func TestBadFrameSkipEmitsLossDiagnostic(t *testing.T) {
	diags := codec.DiagnosticsFromNotes(
		[]string{codec.BadFrameSkipNote(3)}, "anthropic", "gemini", codec.StageStream)
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d", len(diags))
	}
	d := diags[0]
	if d.Action != codec.ActionDropped || d.Severity != codec.SeverityLoss {
		t.Fatalf("bad frame skip must be dropped/loss, got action=%s sev=%s", d.Action, d.Severity)
	}
	if !codec.HasLoss(diags) {
		t.Fatal("HasLoss must be true for skipped stream frames")
	}
}

// 真实四协议流解码器遇到坏帧后，其 StreamNotes 经适配器也必须产出 loss 诊断。
func TestBadFrameStreamNotesBecomeLossAcrossProtocols(t *testing.T) {
	for _, up := range outboundNames() {
		pair, ok := multiDocLines[up]
		if !ok {
			continue
		}
		raw := "data: " + pair[0] + "\n\n" +
			"data: {\"type\":\n\n" +
			"data: " + pair[1] + "\n\n"
		_, notes := decodeStreamWithNotes(t, up, raw)
		var skipNotes []string
		for _, n := range notes {
			if strings.Contains(n, "malformed stream frame") {
				skipNotes = append(skipNotes, n)
			}
		}
		if len(skipNotes) == 0 {
			t.Fatalf("%s: expected skip note, got %v", up, notes)
		}
		diags := codec.DiagnosticsFromNotes(skipNotes, up, "chat_completions", codec.StageStream)
		if !codec.HasLoss(diags) {
			t.Fatalf("%s: bad frame notes produced no loss diagnostic: %+v", up, diags)
		}
	}
}

// TestSanitizeDiagnosticRedactsSecretsAndBoundsReason 钉住 F-05a：密钥、
// 长 base64 签名、非法 UTF-8 与超长文本不得原样进入 Diagnostic。
func TestSanitizeDiagnosticRedactsSecretsAndBoundsReason(t *testing.T) {
	secrets := []string{
		"sk-ant-api03-AbCdEf0123456789XYZ",
		"Bearer abcdefgh12345678.ijklMNOP",
		"ghp_0123456789abcdefABCDEF",
		"gho_0123456789abcdefABCDEF",
		"AKIAIOSFODNN7EXAMPLE",
		"xoxb-123456789012-abcdefgh",
	}
	sig := strings.Repeat("QmFzZTY0U2lnbmF0dXJl", 15) // 300 字节 base64 形态签名
	longUTF8 := strings.Repeat("推", 200)              // 600 字节多字节文本

	in := codec.Diagnostic{
		Code:   "dropped:" + strings.Repeat("k", 120),
		Path:   "/messages/" + strings.Repeat("a", 300),
		Reason: "bad param \xff\xfe leaked " + strings.Join(secrets, " ") + " sig=" + sig + " body=" + longUTF8,
	}
	out := codec.SanitizeDiagnostic(in)
	for _, s := range secrets {
		if strings.Contains(out.Reason, s) {
			t.Fatalf("credential leaked into Reason: %q", out.Reason)
		}
		if strings.Contains(out.Reason, s[:10]) {
			t.Fatalf("credential prefix leaked: %q", out.Reason)
		}
	}
	if strings.Contains(out.Reason, sig[:40]) {
		t.Fatalf("base64 signature leaked into Reason")
	}
	if !strings.Contains(out.Reason, "<redacted-credential>") || !strings.Contains(out.Reason, "<opaque:len=") {
		t.Fatalf("expected redaction placeholders, got %q", out.Reason)
	}
	if len(out.Reason) > 512 || !utf8.ValidString(out.Reason) {
		t.Fatalf("Reason bound/UTF-8 violated: len=%d", len(out.Reason))
	}
	if len(out.Path) > 256 || !utf8.ValidString(out.Path) {
		t.Fatalf("Path bound violated: len=%d", len(out.Path))
	}
	if len(out.Code) > 96 || !utf8.ValidString(out.Code) {
		t.Fatalf("Code bound violated: len=%d", len(out.Code))
	}
	if again := codec.SanitizeDiagnostic(out); again != out {
		t.Fatalf("SanitizeDiagnostic must be idempotent:\n%+v\n%+v", out, again)
	}

	// 适配器出口同样必经脱敏与限长。
	viaNotes := codec.DiagnosticsFromNotes([]string{"dropped api_key (" + in.Reason}, "a", "b", codec.StageEncodeRequest)
	if len(viaNotes) != 1 || strings.Contains(viaNotes[0].Reason, secrets[0]) || len(viaNotes[0].Reason) > 512 {
		t.Fatalf("DiagnosticsFromNotes must sanitize Reason: %+v", viaNotes)
	}
}

func TestDiagnosticVerbsAndForwardedWhitelist(t *testing.T) {
	cases := []struct {
		note   string
		action codec.Action
		sev    codec.Severity
	}{
		{"synthesized an id for 2 streamed tool call(s) that ended without one", codec.ActionSynthesized, codec.SeverityInfo},
		{"estimated 128 input tokens from byte length", codec.ActionEstimated, codec.SeverityInfo},
		{"forwarded logprobs but the result is not returned (anthropic cannot return it)", codec.ActionForwarded, codec.SeverityLoss},
		{"forwarded item id to same protocol", codec.ActionForwarded, codec.SeverityInfo},
		{"orphan tool_result \"tu_1\" demoted to text", codec.ActionRewritten, codec.SeverityLoss},
		{"downgraded 1 custom tool output(s) to ordinary function results", codec.ActionRewritten, codec.SeverityLoss},
		{"reordered tool_result \"tu_1\" next to its tool_use", codec.ActionRewritten, codec.SeverityInfo},
		{codec.MultipleJSONDocsNote, codec.ActionRewritten, codec.SeverityInfo},
		{"frobnicate some unlisted state", codec.ActionRewritten, codec.SeverityLoss},
	}
	for _, tc := range cases {
		diags := codec.DiagnosticsFromNotes([]string{tc.note}, "a", "b", codec.StageEncodeRequest)
		if len(diags) != 1 || diags[0].Action != tc.action || diags[0].Severity != tc.sev {
			t.Fatalf("note %q -> %+v, want action=%s sev=%s", tc.note, diags, tc.action, tc.sev)
		}
	}

	// F-05b④ 真实生产路径：DescribeLossy 的 unreturned 注记经适配器报 loss。
	tl := true
	notes := codec.DescribeLossy(&ir.Request{Model: "m", LogProbs: &tl}, "test", codec.Capabilities{LogProbs: true})
	var forwarded []string
	for _, n := range notes {
		if strings.HasPrefix(n, "forwarded logprobs") {
			forwarded = append(forwarded, n)
		}
	}
	if len(forwarded) == 0 {
		t.Fatalf("expected DescribeLossy to emit forwarded logprobs note, got %v", notes)
	}
	if diags := codec.DiagnosticsFromNotes(forwarded, "a", "b", codec.StageEncodeRequest); !codec.HasLoss(diags) {
		t.Fatalf("forwarded logprobs loss was downgraded to info: %+v", diags)
	}
}

// TestShapeToolSchemaInfoNeverSwallowsOtherToolLoss 走公开 ShapeRequest 验证
// 工具 A 的 schema 补 type（info rewrite）不再吞掉工具 B 的 schema 深度超限（loss drop）。
func TestShapeToolSchemaInfoNeverSwallowsOtherToolLoss(t *testing.T) {
	// 工具 B 含目标方言不接受的 "not" 关键字 → 触发 loss drop。
	bSchema := `{"type":"object","not":{"type":"string"}}`
	caps := codec.Capabilities{SchemaDialect: schemadialect.Dialect{Drop: []string{"not"}}}
	for _, tools := range [][]ir.Tool{
		{
			{Name: "a_info", Schema: `{"properties":{"q":{"type":"string"}}}`},
			{Name: "b_loss", Schema: bSchema},
		},
		{
			{Name: "b_loss", Schema: bSchema},
			{Name: "a_info", Schema: `{"properties":{"q":{"type":"string"}}}`},
		},
	} {
		req := &ir.Request{
			Model: "m",
			Messages: []ir.Message{{
				Role: ir.RoleUser, Content: []ir.Block{{Type: ir.BlockText, Text: "hi"}},
			}},
			Tools: tools,
		}
		notes := codec.ShapeRequest(req, codec.ProtocolAnthropic, caps)
		joined := strings.Join(notes, "\n")
		if !strings.Contains(joined, "rewrote tool schema") || !strings.Contains(joined, "dropped tool schema") {
			t.Fatalf("expected both tool schema rewrite(info) and drop(loss) notes, got %v", notes)
		}
		if diags := codec.DiagnosticsFromNotes(notes, "anthropic", "anthropic", codec.StageEncodeRequest); !codec.HasLoss(diags) {
			t.Fatalf("loss from deep schema was hidden: %+v", diags)
		}
	}
}
