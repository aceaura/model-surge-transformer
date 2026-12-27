package codec

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/internal/textsafe"
)

// 诊断字段出口硬上限（设计文档 §21.3.4「字段级容量上限与脱敏」）。
const (
	maxDiagnosticCodeBytes   = 96
	maxDiagnosticPathBytes   = 256
	maxDiagnosticReasonBytes = 512
	minOpaqueTokenLen        = 40
)

var (
	// diagCredentialRe 覆盖主流 API 密钥、Bearer token、GitHub PAT/OAuth、
	// AWS Access Key ID 与 Slack token。大小写不敏感以兜住 "bearer " 写法。
	diagCredentialRe = regexp.MustCompile(
		`(?i)(sk-[A-Za-z0-9_-]{6,}|bearer\s+[A-Za-z0-9._~+-]{8,}|ghp_[A-Za-z0-9]{12,}|gho_[A-Za-z0-9]{12,}|AKIA[0-9A-Z]{16}|xox[baprs]-[A-Za-z0-9-]{8,})`)
	// diagOpaqueTokenRe 匹配连续 ≥40 字符的 base64/hex 形态串（思考签名、
	// encrypted_content、redacted_thinking.data、图片 base64 等）。
	diagOpaqueTokenRe = regexp.MustCompile(`[A-Za-z0-9+/=_-]{40,}`)
)

// SanitizeDiagnostic 在诊断出口统一清洗与限长（设计 §21.3.4，修复 F-05a）：
//   - Reason：先 textsafe.Clean 剔除非法 UTF-8 字节，再掩码凭据与长 base64/hex
//     不透明串，最后 textsafe.Truncate 截到 ≤512 字节（UTF-8 安全，不切半字）。
//   - Path：Clean + ≤256 字节；Code：Clean + ≤96 字节。
//
// 纯函数、无副作用，可在构造任意 Diagnostic（含自定义 codec 直出的结构体）
// 时重复调用。说明模板本身带自然语言空格，不做「含空格多即整段抹除」，避免把
// BadFrameSkipNote 等合法长说明整段抹掉——用户正文防护依靠编码规范不拼正文 +
// 长无空白 token（≥40 字符且非纯小写单词）必被 opaque 掩码。
func SanitizeDiagnostic(d Diagnostic) Diagnostic {
	d.Code = textsafe.Truncate(textsafe.Clean(d.Code), maxDiagnosticCodeBytes)
	d.Path = textsafe.Truncate(textsafe.Clean(d.Path), maxDiagnosticPathBytes)
	reason := textsafe.Clean(d.Reason)
	reason = diagCredentialRe.ReplaceAllString(reason, "<redacted-credential>")
	reason = diagOpaqueTokenRe.ReplaceAllStringFunc(reason, func(tok string) string {
		// 路径形态（含 / 分隔目录层级，如 /properties/...）不当 base64 抹掉；
		// 但含 / 的 base64 尾段仍会被 regex 拆成 <40 字符片段之外的部分，
		// 因此只对明显路径（含 "/." 或以 "/" 开头）豁免。
		if strings.Contains(tok, "/.") {
			return tok
		}
		// 纯小写英文长单词（无数字、无大写、无 +/= 填充）极可能是标识符而非密文；
		// 但只要含大写或数字就按不透明串掩码，宁可多掩不漏密钥。
		if isLowerAlphaWord(tok) {
			return tok
		}
		return "<opaque:len=" + strconv.Itoa(len(tok)) + ">"
	})
	d.Reason = textsafe.Truncate(reason, maxDiagnosticReasonBytes)
	return d
}

func isLowerAlphaWord(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 'a' || c > 'z' {
			return false
		}
	}
	return true
}
