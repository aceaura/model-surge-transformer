package codec

import (
	"fmt"
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// isClaudeCanonicalID 只匹配 Claude API 裸规范模型 ID（可选 8 位日期快照后缀），
// 排除 Bedrock 的 anthropic.claude-* 前缀、带 : 的版本/ARN ID 与自定义别名。
func isClaudeCanonicalID(m string, base string) bool {
	m = strings.ToLower(strings.TrimSpace(m))
	if m == base {
		return true
	}
	if !strings.HasPrefix(m, base+"-") {
		return false
	}
	suf := m[len(base)+1:]
	if len(suf) != 8 {
		return false
	}
	for i := 0; i < len(suf); i++ {
		if suf[i] < '0' || suf[i] > '9' {
			return false
		}
	}
	return strings.HasPrefix(base, "claude-")
}

func computerVersionRejectedOnModel(serverType, model string) bool {
	switch serverType {
	case "computer_20251124":
		// Claude API / Google managed 上只收 computer_toolset_20260801 的 5.5/5.6/5.2 代
		//（Bedrock 另行接受 20251124 的 anthropic.* / : 版本 ID 不在此匹配）。
		for _, b := range []string{
			"claude-opus-5-5", "claude-opus-5-6", "claude-sonnet-5-5",
			"claude-sonnet-5-6", "claude-fable-5-2", "claude-mythos-5-2",
		} {
			if isClaudeCanonicalID(model, b) {
				return true
			}
		}
	case "computer_20250124":
		// 官方明示只支持 computer_20251124 的四个模型，以及 Haiku 5.5 的 20250124 400 规则。
		for _, b := range []string{
			"claude-opus-4-7", "claude-opus-4-6", "claude-sonnet-4-6", "claude-opus-4-5",
			"claude-haiku-5-5",
		} {
			if isClaudeCanonicalID(model, b) {
				return true
			}
		}
	}
	return false
}

// shapeAnthropicComputerToolVersions 剔除目标模型拒收版本（HTTP 400，带 beta 头也拒）的
// computer_* 服务端工具声明，交由后续 shapeToolChoice 校正死引用。
func shapeAnthropicComputerToolVersions(req *ir.Request, c *noteCollector) {
	kept := req.Tools[:0]
	for _, t := range req.Tools {
		if t.ServerType != "" && computerVersionRejectedOnModel(t.ServerType, req.Model) {
			c.drop(fmt.Sprintf("tools[%s]", t.Name), fmt.Sprintf(
				"Anthropic-defined tool type %q is not accepted by model %s (HTTP 400 even with its beta header; model may only accept newer toolset version), removed tool from tools to avoid request rejection",
				t.ServerType, req.Model))
			continue
		}
		kept = append(kept, t)
	}
	req.Tools = kept
}
