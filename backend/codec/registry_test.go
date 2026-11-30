package codec

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

type stubInbound struct{ name string }

func (s stubInbound) Name() string                                        { return s.name }
func (s stubInbound) DecodeRequest(body []byte) (*ir.Request, error)      { return nil, nil }
func (s stubInbound) NewStreamEncoder(req *ir.Request) StreamEncoder      { return nil }
func (s stubInbound) EncodeResponse(resp *ir.Response) ([]byte, error)    { return nil, nil }
func (s stubInbound) RenderError(err *ir.Error) (int, []byte)             { return 0, nil }
func (s stubInbound) RenderStreamError(err *ir.Error) [][]byte            { return nil }

func TestTryRegisterRejectsInvalid(t *testing.T) {
	cases := []struct {
		name string
		c    InboundCodec
		want string
	}{
		{"nil codec", nil, "nil"},
		{"empty name", stubInbound{name: ""}, "empty"},
	}
	for _, tc := range cases {
		err := TryRegisterInbound(tc.c)
		if err == nil {
			t.Fatalf("%s: expected rejection, got nil", tc.name)
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: error %q lacks locator %q", tc.name, err.Error(), tc.want)
		}
	}
}

func TestTryRegisterRejectsDuplicate(t *testing.T) {
	c := stubInbound{name: "dup-probe"}
	if err := TryRegisterInbound(c); err != nil {
		t.Fatalf("first register: %v", err)
	}
	err := TryRegisterInbound(c)
	if err == nil || !strings.Contains(err.Error(), "twice") {
		t.Fatalf("duplicate register: want twice-error, got %v", err)
	}
	// 全局注册表运行期只读且被交叉矩阵枚举：测试探针用完即清理。
	delete(inbound, "dup-probe")
}

func TestTryRegisterOutboundRejectsNilAndEmpty(t *testing.T) {
	if err := TryRegisterOutbound(nil); err == nil || !strings.Contains(err.Error(), "nil") {
		t.Fatalf("nil outbound: want nil-error, got %v", err)
	}
	if err := TryRegisterOutbound(stubOutbound{name: ""}); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("empty outbound: want empty-error, got %v", err)
	}
}

type stubOutbound struct{ name string }

func (s stubOutbound) Name() string                                       { return s.name }
func (s stubOutbound) Caps() Capabilities                                 { return Capabilities{} }
func (s stubOutbound) EncodeRequest(req *ir.Request) ([]byte, error)      { return nil, nil }
func (s stubOutbound) Endpoint(baseURL, nativeModel string, stream bool) (string, map[string]string) {
	return "", nil
}
func (s stubOutbound) NewStreamDecoder() StreamDecoder                    { return nil }
func (s stubOutbound) DecodeResponse(body []byte) (*ir.Response, error)   { return nil, nil }
func (s stubOutbound) DecodeError(status int, header http.Header, body []byte) *ir.Error {
	return nil
}

func TestRegisterPanicsLocatable(t *testing.T) {
	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("expected panic on empty-name registration")
		}
		msg := fmt.Sprint(r)
		if !strings.Contains(msg, "empty") {
			t.Fatalf("panic message lacks locator: %s", msg)
		}
	}()
	RegisterInbound(stubInbound{name: ""})
}