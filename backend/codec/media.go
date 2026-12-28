package codec

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"path"
	"strings"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// SniffMediaType 在上游/客户端没给 media type 时推断一个。
//
// 顺序是文件名后缀、URL 路径后缀、再是 base64 解出的头部魔数。先看名字：
// 后缀是发送方的显式声明，比猜字节更可信。全都无从判断时返回空串，
// 由调用方决定是照发还是降级——旧实现在这里硬编码 image/png，
// 把音频与 PDF 都谎报成图片，上游会拒收。
func SniffMediaType(m *ir.Media) string {
	if m == nil {
		return ""
	}
	// MIME 别名归一与通用二进制类型回落（Bifrost urlsourceinlining / LiteLLM
	// image_handling 同范式）：image/jpg 不是 Anthropic/OpenAI 规范 media_type，
	// application/x-pdf 也非规范 PDF 声明；application/octet-stream 不携带真实
	// 格式信息，继续看文件名后缀、URL 后缀与头部魔数，认不出再退回原值。
	bare := strings.ToLower(strings.TrimSpace(m.MediaType))
	if i := strings.IndexByte(bare, ';'); i >= 0 {
		bare = strings.TrimSpace(bare[:i])
	}
	switch bare {
	case "image/jpg":
		return "image/jpeg"
	case "application/x-pdf":
		return "application/pdf"
	case "audio/x-wav", "audio/vnd.wave":
		// WAV 的常见别名：Apache 按 audio/x-wav 伺服 .wav（mime-db source:
		// apache），audio/vnd.wave 是 IANA 注册别名。三个音频白名单都只列
		// 规范名 audio/wav，不归一就把本可原生送达的 WAV 降级成文本占位。
		return "audio/wav"
	}
	generic := bare == "application/octet-stream" || bare == "binary/octet-stream"
	if m.MediaType != "" && !generic {
		return m.MediaType
	}
	if ext := path.Ext(m.Name); ext != "" {
		if t := mediaTypeByExt(ext); t != "" {
			return t
		}
	}
	if m.URL != "" {
		// 查询串里可能也有点号，只看路径部分。
		u := m.URL
		if i := strings.IndexAny(u, "?#"); i >= 0 {
			u = u[:i]
		}
		if t := mediaTypeByExt(path.Ext(u)); t != "" {
			return t
		}
		// Gemini 原生支持把 YouTube URL 直接作为 fileData.fileUri 传入且可省 mimeType；
		// Vertex 要求非空 mimeType，故按 Bifrost mimeTypeFromURI 归为 video/mp4 发出。
		if pu, err := url.Parse(m.URL); err == nil {
			switch strings.ToLower(strings.TrimSuffix(pu.Hostname(), ".")) {
			case "youtube.com", "www.youtube.com", "m.youtube.com", "youtu.be":
				return "video/mp4"
			}
		}
	}
	if t := sniffMagic(m.Data); t != "" {
		return t
	}
	return m.MediaType
}

func mediaTypeByExt(ext string) string {
	switch strings.ToLower(ext) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".pdf":
		return "application/pdf"
	case ".wav":
		return "audio/wav"
	case ".mp3":
		return "audio/mpeg"
	case ".ogg":
		return "audio/ogg"
	case ".flac":
		return "audio/flac"
	case ".aac", ".m4a":
		return "audio/aac"
	case ".mp4":
		return "video/mp4"
	case ".webm":
		return "video/webm"
	case ".mpeg", ".mpg":
		return "video/mpeg"
	case ".mov":
		return "video/mov"
	case ".avi":
		return "video/avi"
	case ".heic":
		return "image/heic"
	case ".heif":
		return "image/heif"
	case ".txt":
		return "text/plain"
	case ".csv":
		return "text/csv"
	case ".json":
		return "application/json"
	default:
		return ""
	}
}

// sniffMagic 只解前几个字节：整段 base64 可能有几 MB，
// 而所有需要识别的格式都在头部 12 字节内可判。
//
// 两处容错缺一不可，缺了就把一份完全可解码的载荷判成「不知道是什么」，
// 而那个空串随后让 AcceptsMedia 恒假、媒体被整块降级成文本备注：
// 折行（很多 SDK 默认按 76 列断行）与 URL-safe 字母表（- 与 _ 代替 + 与 /）。
func sniffMagic(data string) string {
	head := base64Head(data, 16)
	if head == "" {
		return ""
	}
	raw, err := base64.StdEncoding.DecodeString(head)
	if err != nil {
		// 标准库的两个字母表是独立的编码器，一个失败必须换另一个试。
		raw, err = base64.URLEncoding.DecodeString(head)
		if err != nil {
			return ""
		}
	}
	switch {
	case hasPrefix(raw, "\x89PNG"):
		return "image/png"
	case hasPrefix(raw, "\xff\xd8\xff"):
		return "image/jpeg"
	case hasPrefix(raw, "GIF8"):
		return "image/gif"
	case hasPrefix(raw, "%PDF"):
		return "application/pdf"
	case hasPrefix(raw, "RIFF"):
		// RIFF 是容器而不是格式：webp 图片与 wav 音频都以它开头，
		// 真正的格式写在第 8-11 字节。只看前四字节会把 webp 图片判成音频，
		// 于是 MediaKindFor 把它归到 BlockAudio，出站按音频块编码。
		if len(raw) >= 12 && string(raw[8:12]) == "WEBP" {
			return "image/webp"
		}
		return "audio/wav"
	case hasPrefix(raw, "OggS"):
		return "audio/ogg"
	case hasPrefix(raw, "fLaC"):
		return "audio/flac"
	case hasPrefix(raw, "ID3"), hasPrefix(raw, "\xff\xfb"):
		return "audio/mpeg"
	default:
		return ""
	}
}

// base64Head 取前 n 个非空白的 base64 字符，向下取整到 4 的整数倍。
//
// 边扫边剥而不是先截 n 个字符再剥空白：后者遇到一个折行就只剩 n-1 个有效字符，
// 向下取整后少解出 3 字节，而 RIFF/webp 这类要看到第 12 字节才能判。
// 也不整串 strings.Map：载荷可能几 MB，为读头部扫一整串正是 n 这个窗口要避免的。
func base64Head(data string, n int) string {
	buf := make([]byte, 0, n)
	for i := 0; i < len(data) && len(buf) < n; i++ {
		switch c := data[i]; c {
		case '\n', '\r', '\t', ' ':
			// base64 的折行与缩进不是载荷的一部分。
		default:
			buf = append(buf, c)
		}
	}
	// base64 每 4 字符解出 3 字节，不足 4 的那几个字符解不出来。
	return string(buf[:len(buf)/4*4])
}

func hasPrefix(raw []byte, want string) bool {
	return len(raw) >= len(want) && string(raw[:len(want)]) == want
}

// DowngradeMedia 把目标协议表达不了的媒体块改写成说明性文本。
//
// 降级而非丢弃：模型至少要知道「这里本来有个 PDF」，
// 否则用户提到「上面那份文件」时模型会答得莫名其妙。
// 也不整体拒收——一次附件不该打挂整轮对话。
func DowngradeMedia(b ir.Block) ir.Block {
	label := string(b.Type)
	var detail string
	if b.Media != nil {
		media := SniffMediaType(b.Media)
		switch {
		case b.Media.Name != "" && media != "":
			detail = fmt.Sprintf("%s, %s", b.Media.Name, media)
		case b.Media.Name != "":
			detail = b.Media.Name
		case media != "":
			detail = media
		}
		if b.Media.URL != "" {
			if detail != "" {
				detail += ", "
			}
			detail += b.Media.URL
		}
	}
	text := fmt.Sprintf("[%s attachment omitted: the target model cannot read it", label)
	if detail != "" {
		text += " — " + detail
	}
	return ir.Block{Type: ir.BlockText, Text: text + "]", CacheCtl: b.CacheCtl}
}

// HTTPSourceURL 判断远程媒体引用是否是上游拉取器可访问的 http(s) URL。
// Anthropic 的 image/document url source 只拉取 http/https，不认 gs:// 等
// 对象存储私有 scheme（gs:// 仅 Vertex/Gemini 原生 fileData 支持）。
func HTTPSourceURL(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return false
	}
	return u.Scheme == "http" || u.Scheme == "https"
}

// OpenAIImageURLFetchable 判断图片引用是否能被 OpenAI 系（chat_completions
// image_url / responses input_image）上游拉取器投递：只认 http(s) 远程 URL
// 与内联 data: URI。gs:// / ftp:// / file:// 等私有 scheme 取不到，直传会被
// 上游按 invalid_image_url 拒整轮。
func OpenAIImageURLFetchable(raw string) bool {
	s := strings.TrimSpace(raw)
	return HTTPSourceURL(s) || strings.HasPrefix(s, "data:")
}

// GeminiFileURIFetchable 判断媒体引用是否能写进 Gemini fileData.fileUri：
// 只认 http(s) 与 gs://（Vertex/Gemini 原生对象存储）。ftp:// / file:// 等
// 私有 scheme 取不到，直传会被上游拒整轮。
func GeminiFileURIFetchable(raw string) bool {
	s := strings.TrimSpace(raw)
	return HTTPSourceURL(s) || strings.HasPrefix(s, "gs://")
}

// FilePartBlockKind 给出通用文件槽位（chat 的 file part / responses 的
// input_file）里一块媒体应归的 IR 块类型。
//
// 纯 file_id 引用（base64 与 URL 两载体全空、只剩文件引用）一律落 BlockFile：
// 客户端选的是通用文件槽位，filename 只是描述性元数据，不是内容类型声明。
// 没有字节时按文件名后缀嗅成 image/audio 会把引用误投进图片/音频的专用编码
// 路径——chat 出站对 file_id-only 图片整块跳过（本可经 file part 原样投递的
// 引用凭空消失）、responses 同族往返把 input_file 改写成 input_image /
// input_audio（wire 形状损坏），且诊断谎称「图片槽位不认 file_id」（客户端
// 用的根本不是图片槽位）。有载荷（base64/URL）时仍按嗅探类型分流，保住
// 「这是图片还是文档」的语义（与 MediaKindFor 同口径）。
func FilePartBlockKind(m *ir.Media) ir.BlockType {
	if m != nil && m.Data == "" && m.URL == "" && m.FileID != "" {
		return ir.BlockFile
	}
	return MediaKindFor(SniffMediaType(m))
}

// MediaKindFor 给出 media type 所属的 IR 块类型，供解码侧把
// 协议自带的宽泛容器（如 responses 的 input_file）归到正确的类型。
func MediaKindFor(mediaType string) ir.BlockType {
	switch {
	case strings.HasPrefix(mediaType, "image/"):
		return ir.BlockImage
	case strings.HasPrefix(mediaType, "audio/"):
		return ir.BlockAudio
	case mediaType == "application/pdf":
		return ir.BlockDocument
	default:
		return ir.BlockFile
	}
}
