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
// Reason 仅供人读。不含凭据、对话正文、媒体 base64 或加密推理正文
// （来源注记已经 textsafe 脱敏）。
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

// noteVerb 从自由文本注记提取动作动词。注记措辞由 lossy.go 集中产生，
// 动词集合封闭；未知动词归 rewritten 保守报损。
func noteVerb(note string) (Action, string) {
	switch {
	case strings.HasPrefix(note, "dropped "):
		return ActionDropped, strings.TrimPrefix(note, "dropped ")
	case strings.HasPrefix(note, "filled in "):
		return ActionFilled, strings.TrimPrefix(note, "filled in ")
	case strings.HasPrefix(note, "forwarded "):
		return ActionForwarded, strings.TrimPrefix(note, "forwarded ")
	case strings.HasPrefix(note, "rewrote "):
		return ActionRewritten, strings.TrimPrefix(note, "rewrote ")
	case strings.HasPrefix(note, "ignored override of "):
		return ActionRejected, trimFieldSubject(strings.TrimPrefix(note, "ignored override of "))
	case strings.HasPrefix(note, "ignored default of "):
		return ActionRejected, trimFieldSubject(strings.TrimPrefix(note, "ignored default of "))
	case strings.HasPrefix(note, "prefixed "):
		return ActionRewritten, strings.TrimPrefix(note, "prefixed ")
	case strings.HasPrefix(note, "truncated "):
		return ActionTruncated, strings.TrimPrefix(note, "truncated ")
	default:
		return ActionRewritten, note
	}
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
// dropped 计为 loss，其余动作计为 info（结构修复/兜底/透传不丢语义）。
func DiagnosticsFromNotes(notes []string, from, to string, stage Stage) []Diagnostic {
	if len(notes) == 0 {
		return nil
	}
	out := make([]Diagnostic, 0, len(notes))
	for _, n := range notes {
		action, subject := noteVerb(n)
		key := fieldKey(subject)
		sev := SeverityInfo
		if action == ActionDropped || action == ActionTruncated {
			sev = SeverityLoss
		}
		path := key
		if m := diagPathRe.FindString(subject); m != "" && strings.Contains(m, "[") {
			path = m
		}
		out = append(out, Diagnostic{
			Code:      string(action) + ":" + key,
			Severity:  sev,
			Stage:     stage,
			Path:      path,
			From:      from,
			To:        to,
			Action:    action,
			Reason:    n,
			ItemCount: 1,
		})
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
