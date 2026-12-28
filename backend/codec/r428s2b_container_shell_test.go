// Placement: backend/codec/r428s2b_container_shell_test.go
// Package: codec_test
// Run from backend/: go test ./codec -run '^TestR428S2B' -count=1 -v
//
// container 的空对象壳（{} / { } / {"skills":[]} / {"id":""} 等无 id 无 skills
// 的对象）语义等于 null/缺席：没有容器复用标识、没有技能声明，上游行为与完全
// 没给一致。解码须归一为 nil（与 null→nil 一致），否则跨族误报「dropped
// container」假阳性注记、同族往返还回写空串简写 container:""（emptycontainerloss
// 自述不变量：注记当且仅当真实丢弃，误报与漏报同为缺口）。string 简写与
// {id,skills} 实载荷行为逐字不变；畸形对象照旧报错。
package codec_test

import (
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

const r428s2bReqPrefix = `{"model":"m","max_tokens":10,"messages":[{"role":"user","content":"hi"}],`

var r428s2bForeign = []string{codec.ProtocolChatCompletions, codec.ProtocolResponses, codec.ProtocolGemini}

func r428s2bDecode(t *testing.T, containerRaw string) *ir.Request {
	t.Helper()
	ic, ok := codec.Inbound(codec.ProtocolAnthropic)
	if !ok {
		t.Fatal("anthropic inbound not registered")
	}
	body := r428s2bReqPrefix + `"container":` + containerRaw + `}`
	req, err := ic.DecodeRequest([]byte(body))
	if err != nil {
		t.Fatalf("DecodeRequest(container=%s): %v", containerRaw, err)
	}
	return req
}

func r428s2bNotes(t *testing.T, req *ir.Request, name string) string {
	t.Helper()
	oc, ok := codec.Outbound(name)
	if !ok {
		t.Fatalf("outbound %q not registered", name)
	}
	return strings.Join(codec.DescribeLossy(req, name, oc.Caps()), "; ")
}

// 核心：无 id 无 skills 的空对象壳解码归一为 nil（与 null/缺席一致）。
func TestR428S2BEmptyObjectDecodesNil(t *testing.T) {
	for _, raw := range []string{`{}`, `{ }`, `{"skills":[]}`, `{"id":""}`, `{"id":"","skills":null}`} {
		if req := r428s2bDecode(t, raw); req.Container != nil {
			t.Errorf("container=%s 应归一为 nil，实得 %+v", raw, req.Container)
		}
	}
}

// 核心：空对象壳跨族不得误报 container 丢弃（归一为 nil 后自然静默）。
func TestR428S2BEmptyObjectCrossFamilySilent(t *testing.T) {
	req := r428s2bDecode(t, `{}`)
	for _, name := range r428s2bForeign {
		if got := r428s2bNotes(t, req, name); strings.Contains(got, "container") {
			t.Errorf("container={} 在 %s 被误报丢弃：%q", name, got)
		}
	}
}

// 核心：空对象壳同族出站不再回写空串简写，container 键整体缺席。
func TestR428S2BEmptyObjectNoEmptyStringRewrite(t *testing.T) {
	req := r428s2bDecode(t, `{}`)
	oc, _ := codec.Outbound(codec.ProtocolAnthropic)
	out, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("EncodeRequest: %v", err)
	}
	if strings.Contains(string(out), "container") {
		t.Errorf("空对象壳同族不应回写 container 键：%s", out)
	}
}

// 对照：string 简写行为逐字不变（解码保真、同族回写简写）。
func TestR428S2BStringShorthandUnchanged(t *testing.T) {
	req := r428s2bDecode(t, `"cnt_Wx9kLm2pQ7"`)
	if req.Container == nil || req.Container.ID != "cnt_Wx9kLm2pQ7" || len(req.Container.Skills) != 0 {
		t.Fatalf("string 简写解码漂移：%+v", req.Container)
	}
	oc, _ := codec.Outbound(codec.ProtocolAnthropic)
	out, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("EncodeRequest: %v", err)
	}
	if !strings.Contains(string(out), `"container":"cnt_Wx9kLm2pQ7"`) {
		t.Errorf("string 简写回写漂移：%s", out)
	}
}

// 对照：{id,skills} 实载荷解码保真、跨族照旧报损、同族对象形态回写。
func TestR428S2BPopulatedObjectUnchanged(t *testing.T) {
	raw := `{"id":"cnt_Wx9kLm2pQ7","skills":[{"skill_id":"skill_Wx9kLm2pQ7","type":"custom","version":"v2"}]}`
	req := r428s2bDecode(t, raw)
	ct := req.Container
	if ct == nil || ct.ID != "cnt_Wx9kLm2pQ7" || len(ct.Skills) != 1 ||
		ct.Skills[0] != (ir.Skill{SkillID: "skill_Wx9kLm2pQ7", Type: "custom", Version: "v2"}) {
		t.Fatalf("实载荷解码漂移：%+v", ct)
	}
	for _, name := range r428s2bForeign {
		if got := r428s2bNotes(t, req, name); !strings.Contains(got, "dropped container") {
			t.Errorf("%s 实载荷 container 未报丢弃：%q", name, got)
		}
	}
	oc, _ := codec.Outbound(codec.ProtocolAnthropic)
	out, err := oc.EncodeRequest(req)
	if err != nil {
		t.Fatalf("EncodeRequest: %v", err)
	}
	var wire map[string]json.RawMessage
	if err := json.Unmarshal(out, &wire); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	var obj struct {
		ID     string `json:"id"`
		Skills []struct {
			SkillID string `json:"skill_id"`
			Type    string `json:"type"`
			Version string `json:"version"`
		} `json:"skills"`
	}
	if err := json.Unmarshal(wire["container"], &obj); err != nil {
		t.Fatalf("container 应为对象形态：%s", wire["container"])
	}
	if obj.ID != "cnt_Wx9kLm2pQ7" || len(obj.Skills) != 1 || obj.Skills[0].SkillID != "skill_Wx9kLm2pQ7" {
		t.Errorf("实载荷对象回写漂移：%s", wire["container"])
	}
}

// 对照：缺席/null 仍为 nil，全协议静默。
func TestR428S2BNullAbsentStillNil(t *testing.T) {
	ic, _ := codec.Inbound(codec.ProtocolAnthropic)
	bodies := []string{
		`{"model":"m","max_tokens":10,"messages":[{"role":"user","content":"hi"}]}`,
		r428s2bReqPrefix + `"container":null}`,
	}
	for _, body := range bodies {
		req, err := ic.DecodeRequest([]byte(body))
		if err != nil {
			t.Fatalf("DecodeRequest: %v", err)
		}
		if req.Container != nil {
			t.Fatalf("缺席/null 应为 nil：%+v", req.Container)
		}
		for _, name := range append([]string{codec.ProtocolAnthropic}, r428s2bForeign...) {
			if got := r428s2bNotes(t, req, name); strings.Contains(got, "container") {
				t.Errorf("%s 缺席/null 误报：%q", name, got)
			}
		}
	}
}

// 对照：畸形 container（id 非字符串）照旧报错，不被空壳归一吞掉。
func TestR428S2BMalformedStillErrors(t *testing.T) {
	ic, _ := codec.Inbound(codec.ProtocolAnthropic)
	if _, err := ic.DecodeRequest([]byte(r428s2bReqPrefix + `"container":{"id":42}}`)); err == nil {
		t.Fatal("畸形 container 应报错")
	}
}