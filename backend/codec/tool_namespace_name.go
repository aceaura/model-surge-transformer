package codec

import (
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// CrossFamilyToolUseName 返回非 Responses 协议线上历史调用应使用的函数名。
//
// Responses 的 namespace 容器工具在入站时已被 appendNamespaceTools 以
// <namespace>__<child> 限定名展开成扁平工具声明；但历史 function_call 条目
// 上 IR 仍保存裸子名 ToolUse.Name 与 ResponsesNamespace。非 Responses 协议
// 只有单一扁平函数名槽位，若不合成同一限定名，上游收到的历史调用名（如 get）
// 就不在已声明工具集（weather__get）里；Gemini 的 functionCall / functionResponse
// 也会因 name 与 functionDeclarations 对不上而错配或被上游拒绝。
func CrossFamilyToolUseName(tu *ir.ToolUse) string {
	if tu == nil {
		return ""
	}
	if tu.Kind != ir.ToolCustom && tu.ResponsesNamespace != "" && tu.Name != "" {
		return QualifyNamespaceFunctionName(tu.ResponsesNamespace, tu.Name)
	}
	return tu.Name
}

// QualifyNamespaceFunctionName 与 Responses namespace 子工具展开规则同源，
// 保证声明侧展开名与历史调用侧限定名逐字节一致。
func QualifyNamespaceFunctionName(namespaceName, childName string) string {
	namespaceName = strings.TrimSpace(namespaceName)
	childName = strings.TrimSpace(childName)
	if childName == "" || namespaceName == "" || strings.HasPrefix(childName, "mcp__") {
		return childName
	}
	if childName == namespaceName || strings.HasPrefix(childName, namespaceName+"__") {
		return childName
	}
	if strings.HasSuffix(namespaceName, "__") {
		return namespaceName + childName
	}
	return namespaceName + "__" + childName
}
