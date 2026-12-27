package codec

import (
	"regexp"
	"strings"
)

// Severity 诊断严重度。loss 为真实语义丢失，info 为结构修复或兜底填充。
type Severity string

const (
	SeverityLoss Severity = "loss"
	SeverityInfo Severity = "info"
)

// Stage 诊断发生阶段。
type Stage string

const (
	StageDecodeRequest  Stage = "decode_request"
	StageEncodeRequest  Stage = "encode_request"
	StageDecodeResponse Stage = "decode_response"
	StageEncodeResponse Stage = "encode_response"
	StageStream         Stage = "stream"
)

// Action 有损动作类别，与设计文档 §6.4 对齐。
type Action string

const (
	ActionDropped     Action = "dropped"
	ActionRewritten   Action = "rewritten"
	ActionTruncated   Action = "truncated"
	ActionSynthesized Action = "synthesized"
	ActionEstimated   Action = "estimated"
	ActionRejected    Action = "rejected"
	ActionForwarded   Action = "forwarded"
	ActionFilled      Action = "filled"
)

// Diagnostic 是结构化有损诊断：Code 稳定可聚合，Path 定位字段，
// Reason 仅供人读。所有经 DiagnosticsFromNotes 产出的条目以及显式调用
// SanitizeDiagnostic 的自定义诊断均经过 UTF-8 清洗、凭据/base64 掩码与
// 字节上限截断（Code ≤96B、Path ≤256B、Reason ≤512B）。
type Diagnostic struct {
	Code      string   `json:"code"`
	Severity  Severity `json:"severity"`
	Stage     Stage    `json:"stage"`
	Path      string   `json:"path"`
	From      string   `json:"from"`
	To        string   `json:"to"`
	Action    Action   `json:"action"`
	Reason    string   `json:"reason"`
	ItemCount int      `json:"item_count"`
}

var (
	diagPathRe  = regexp.MustCompile(`[a-zA-Z_]+(?:\[\d+\])?(?:\.[a-zA-Z_]+(?:\[\d+\])?)*`)
	diagIndexRe = regexp.MustCompile(`\[\d+\]`)
	diagSpaceRe = regexp.MustCompile(`[^a-z0-9_/.]+`)
)

// noteVerb 从自由文本注记提取动作动词与是否有损。
// 动词集合封闭；未列出的未知前缀保守判 SeverityLoss（兑现上方注释承诺，
// 杜绝未知措辞落入 default 被洗成 info）。
func noteVerb(note string) (Action, string, bool) {
	switch {
	case strings.HasPrefix(note, "dropped "):
		return ActionDropped, strings.TrimPrefix(note, "dropped "), true
	case strings.HasPrefix(note, "skipped "):
		// 含 BadFrameSkipNote（F-05e）与解码期丢弃的不支持工具/声明：均为真实丢失。
		return ActionDropped, strings.TrimPrefix(note, "skipped "), true
	case strings.HasPrefix(note, "truncated "):
		return ActionTruncated, strings.TrimPrefix(note, "truncated "), true
	case strings.HasPrefix(note, "orphan "), strings.HasPrefix(note, "duplicate "):
		// ir.Sanitize 把孤儿/重复 tool_result 降级为纯文本块，工具配对语义丢失。
		return ActionRewritten, firstWords(note, 2), true
	case strings.HasPrefix(note, "downgraded "), strings.HasPrefix(note, "folded "):
		// custom 工具降级普通函数、toolConfig VALIDATED/未知模式折成 auto：保证等级丢失。
		return ActionRewritten, firstWords(note, 2), true
	case strings.HasPrefix(note, "rewrapped "):
		return ActionRewritten, "tool arguments", true
	case strings.HasPrefix(note, "passed through "):
		return ActionRewritten, "malformed tool arguments", true
	case strings.HasPrefix(note, "could not enforce "):
		return ActionRewritten, trimFieldSubject(strings.TrimPrefix(note, "could not enforce ")), true
	case strings.HasPrefix(note, "upstream ignored the streaming request"):
		return ActionRewritten, "streaming", true
	case strings.HasPrefix(note, "forwarded "):
		subj := strings.TrimPrefix(note, "forwarded ")
		// 白名单仅放已知无损透传（item id 本地回显）；logprobs 等「发出去了
		// 但结果回不来」的 forwarded 注记（lossy.go unreturned）属真实丢失（F-05b④）。
		if strings.HasPrefix(subj, "item id") {
			return ActionForwarded, subj, false
		}
		return ActionForwarded, subj, true
	case strings.HasPrefix(note, "synthesized "):
		return ActionSynthesized, strings.TrimPrefix(note, "synthesized "), false
	case strings.HasPrefix(note, "estimated "):
		return ActionEstimated, strings.TrimPrefix(note, "estimated "), false
	case strings.HasPrefix(note, "filled in "):
		return ActionFilled, strings.TrimPrefix(note, "filled in "), false
	case strings.HasPrefix(note, "replaced "):
		return ActionRewritten, trimFieldSubject(strings.TrimPrefix(note, "replaced ")), true
	case strings.HasPrefix(note, "rewrote "):
		return ActionRewritten, strings.TrimPrefix(note, "rewrote "), false
	case strings.HasPrefix(note, "ignored override of "):
		return ActionRejected, trimFieldSubject(strings.TrimPrefix(note, "ignored override of ")), false
	case strings.HasPrefix(note, "ignored default of "):
		return ActionRejected, trimFieldSubject(strings.TrimPrefix(note, "ignored default of ")), false
	case strings.HasPrefix(note, "prefixed "):
		return ActionRewritten, strings.TrimPrefix(note, "prefixed "), false
	case strings.HasPrefix(note, "reordered "):
		return ActionRewritten, firstWords(note, 2), false
	case strings.HasPrefix(note, "trimmed "):
		return ActionRewritten, firstWords(note, 2), false
	case strings.HasPrefix(note, "merged tool call fragments"):
		return ActionRewritten, "tool call fragments", false
	case strings.HasPrefix(note, MultipleJSONDocsNote):
		return ActionRewritten, "stream line json documents", false
	default:
		return ActionRewritten, note, true
	}
}

// firstWords 取前 n 个空白分隔词作主语，避免把整句原因塞进 Path。
func firstWords(s string, n int) string {
	fields := strings.Fields(s)
	if len(fields) > n {
		fields = fields[:n]
	}
	return strings.Join(fields, " ")
}

// trimFieldSubject 去掉 "ignored override of model: ..." 里的原因尾巴，只留键名。
func trimFieldSubject(s string) string {
	if i := strings.IndexByte(s, ':'); i > 0 {
		return s[:i]
	}
	return s
}

// fieldKey 把注记主语归一成稳定键：截到第一个 " (" 之前，去掉序号与空白。
// 同一字段在多条消息上被丢弃只报一条（DescribeLossy 已去重），键不含序号
// 保证跨请求可聚合。
func fieldKey(subject string) string {
	if i := strings.Index(subject, " ("); i >= 0 {
		subject = subject[:i]
	}
	subject = diagIndexRe.ReplaceAllString(subject, "")
	subject = strings.ToLower(strings.TrimSpace(subject))
	subject = diagSpaceRe.ReplaceAllString(subject, "_")
	subject = strings.Trim(subject, "_")
	if len(subject) > 64 {
		subject = subject[:64]
	}
	if subject == "" {
		subject = "unspecified"
	}
	return subject
}

// DiagnosticsFromNotes 把 EncodeRequestLossy/DecodeResponseLossy 的自由文本
// 注记升级为结构化诊断。from/to 为入口/目标协议名；stage 标明方向。
// 严重度由 noteVerb 的语义表判定（dropped/skipped/truncated 及非白名单
// forwarded 等真实丢失为 loss；结构修复/兜底/本地透传/显式估算为 info），
// 每条出口统一经 SanitizeDiagnostic 脱敏与限长。
func DiagnosticsFromNotes(notes []string, from, to string, stage Stage) []Diagnostic {
	if len(notes) == 0 {
		return nil
	}
	out := make([]Diagnostic, 0, len(notes))
	for _, n := range notes {
		action, subject, lossy := noteVerb(n)
		key := fieldKey(subject)
		sev := SeverityInfo
		if lossy {
			sev = SeverityLoss
		}
		path := key
		if m := diagPathRe.FindString(subject); m != "" && strings.Contains(m, "[") {
			path = m
		}
		out = append(out, SanitizeDiagnostic(Diagnostic{
			Code:      string(action) + ":" + key,
			Severity:  sev,
			Stage:     stage,
			Path:      path,
			From:      from,
			To:        to,
			Action:    action,
			Reason:    n,
			ItemCount: 1,
		}))
	}
	return out
}

// HasLoss 报告诊断集合中是否存在真实语义丢失，供 Strict 策略判定。
func HasLoss(diags []Diagnostic) bool {
	for _, d := range diags {
		if d.Severity == SeverityLoss {
			return true
		}
	}
	return false
}
