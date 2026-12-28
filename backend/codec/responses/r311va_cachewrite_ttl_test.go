package responses

import (
	"strings"
	"testing"
)

// r311vaUsageBody 构造带官方 cache_write_tokens_details（30m/12h 两档）的
// responses 响应体。ttl_30m_tokens=5 + ttl_12h_tokens=15 = cache_write_tokens=20，
// cached_tokens=10，input_tokens=125（含缓存读写子集）。
func r311vaUsageBody(details string) string {
	return `{"id":"resp_ttl","model":"gpt-x","status":"completed",` +
		`"usage":{"input_tokens":125,"output_tokens":20,"total_tokens":145,` +
		`"input_tokens_details":{"cached_tokens":10,"cache_write_tokens":20` + details + `}}}`
}

func r311vaHasTTLNote(notes []string) bool {
	for _, n := range notes {
		if strings.Contains(n, "cache-write TTL breakdown") && strings.Contains(n, "ttl_30m_tokens") {
			return true
		}
	}
	return false
}

// 非流式：上游给了 30m/12h TTL 档位细分，IR 无对应槽位（只有 Anthropic 5m/1h），
// 总量保留但档位归因丢失，必须经 DecodeResponseLossy 注记报出，不得静默。
func TestR311VACacheWriteTTLDetailsDropNoteNonStream(t *testing.T) {
	body := r311vaUsageBody(`,"cache_write_tokens_details":{"ttl_30m_tokens":5,"ttl_12h_tokens":15}`)
	resp, notes, err := DecodeResponseLossy([]byte(body))
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	if resp.Usage.CacheWriteTokens != 20 {
		t.Fatalf("CacheWriteTokens = %d, want 20（总量须保留）", resp.Usage.CacheWriteTokens)
	}
	if !r311vaHasTTLNote(notes) {
		t.Fatalf("30m/12h TTL 档位细分丢弃应报注记，实得 %v", notes)
	}
}

// 流式：同一档位细分经终止帧 usage 抵达，Notes() 必须报出同款注记。
func TestR311VACacheWriteTTLDetailsDropNoteStream(t *testing.T) {
	usage := `"usage":{"input_tokens":125,"output_tokens":20,"total_tokens":145,` +
		`"input_tokens_details":{"cached_tokens":10,"cache_write_tokens":20,` +
		`"cache_write_tokens_details":{"ttl_30m_tokens":5,"ttl_12h_tokens":15}}}`
	d := newStreamDecoder()
	if _, err := d.Feed("", `{"type":"response.completed","response":{"id":"resp_ttl","model":"gpt-x","status":"completed",`+usage+`}}`); err != nil {
		t.Fatalf("Feed: %v", err)
	}
	d.Finish()
	if !r311vaHasTTLNote(d.Notes()) {
		t.Fatalf("流式 30m/12h TTL 档位细分丢弃应报注记，实得 %v", d.Notes())
	}
}

// 控制：cache_write_tokens 总量与新鲜输入扣减在修复前后都成立
// （convertUsage 本就读取 cache_write_tokens），证明 bug 仅在缺注记。
func TestR311VACacheWriteTTLTotalPreserved(t *testing.T) {
	body := r311vaUsageBody(`,"cache_write_tokens_details":{"ttl_30m_tokens":5,"ttl_12h_tokens":15}`)
	resp, _, err := DecodeResponseLossy([]byte(body))
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	if resp.Usage.CacheWriteTokens != 20 || resp.Usage.CacheReadTokens != 10 {
		t.Fatalf("cache_write/cache_read = %d/%d, want 20/10", resp.Usage.CacheWriteTokens, resp.Usage.CacheReadTokens)
	}
	if resp.Usage.InputTokens != 95 {
		t.Fatalf("InputTokens = %d, want 95（125-10-20）", resp.Usage.InputTokens)
	}
}

// 控制：两档全零视为没给，不得误报注记（修复前后皆然）。
func TestR311VACacheWriteTTLZeroNotReported(t *testing.T) {
	body := r311vaUsageBody(`,"cache_write_tokens_details":{"ttl_30m_tokens":0,"ttl_12h_tokens":0}`)
	_, notes, err := DecodeResponseLossy([]byte(body))
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	if r311vaHasTTLNote(notes) {
		t.Fatalf("两档全零不该报 TTL 注记，实得 %v", notes)
	}
}

// 控制：上游没给 cache_write_tokens_details 时不得报 TTL 注记（修复前后皆然）。
func TestR311VACacheWriteTTLNoDetailsNoNote(t *testing.T) {
	body := r311vaUsageBody(``)
	_, notes, err := DecodeResponseLossy([]byte(body))
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	if r311vaHasTTLNote(notes) {
		t.Fatalf("无 TTL 细分不该报注记，实得 %v", notes)
	}
}
