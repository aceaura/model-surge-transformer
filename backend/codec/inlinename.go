package codec

import (
	"strings"
)

// DefaultInlineFileName 为携带内联字节但缺文件名的非图片文档合成带正确扩展名的文件名。
// OpenAI Chat file.file_data 与 Responses input_file.file_data 要求 filename 与载荷
// 扩展名一致，否则上游拒收（Bifrost openAIWireFile/defaultInlineFilename 与
// LiteLLM anthropic_inline_document 的 document.pdf 兜底同范式）。
// 已有 name 原样保留；file_id-only 与图片槽位由调用方绕行，不在此合成。
func DefaultInlineFileName(name, mediaType string) string {
	if name != "" {
		return name
	}
	mt := strings.ToLower(strings.TrimSpace(mediaType))
	switch mt {
	case "application/pdf":
		return "document.pdf"
	case "text/plain":
		return "document.txt"
	case "text/markdown":
		return "document.md"
	case "text/html":
		return "document.html"
	case "text/csv":
		return "document.csv"
	case "application/json":
		return "document.json"
	}
	if _, subtype, ok := strings.Cut(mt, "/"); ok && subtype != "" {
		return "document." + subtype
	}
	return "document.pdf"
}
