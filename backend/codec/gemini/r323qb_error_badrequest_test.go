package gemini

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/aceaura/model-surge-transformer/backend/ir"
)

// 轮次323 W23 Lane B：renderErrorBody 此前对**每一个**错误都无条件挂一个
// google.rpc.BadRequest 明细——即便 err.Param 为空、明细里没有任何
// fieldViolations。给限流（RESOURCE_EXHAUSTED）/鉴权（UNAUTHENTICATED）/
// 上游 5xx（UNAVAILABLE/INTERNAL）这类「请求本身没错」的错误凭空附一个空
// BadRequest，会误导按 error.details 分流的客户端：官方 google-genai SDK 把
// 整份错误 JSON 暴露成 APIError.details，客户端据此判断「改请求」还是「重试」，
// 一个空 BadRequest 把可重试错误伪装成需要修正请求的 INVALID_ARGUMENT。
// 官方 google API 从不给非 BadRequest 错误附 BadRequest 明细。
//
// 判据：BadRequest 明细只在确有字段级违规（err.Param 非空）时出现；无 Param
// 的错误不得携带 BadRequest（details 整体省略或仅含 RetryInfo 等真实明细）。

const r323qbBadRequestType = "type.googleapis.com/google.rpc.BadRequest"

type r323qbDetail struct {
	Type            string `json:"@type"`
	RetryDelay      string `json:"retryDelay"`
	FieldViolations []struct {
		Field       string `json:"field"`
		Description string `json:"description"`
	} `json:"fieldViolations"`
}

func r323qbRenderDetails(t *testing.T, e *ir.Error) (int, []r323qbDetail) {
	t.Helper()
	status, body := RenderError(e)
	var env struct {
		Error struct {
			Details []r323qbDetail `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("RenderError 输出不可解析：%v（%s）", err, body)
	}
	return status, env.Error.Details
}

func r323qbHasBadRequest(details []r323qbDetail) bool {
	for _, d := range details {
		if d.Type == r323qbBadRequestType {
			return true
		}
	}
	return false
}

// 核心：无 Param 的限流错误不得伪造空 BadRequest 明细。
func TestR323QBRateLimitNoFabricatedBadRequest(t *testing.T) {
	e := ir.NewError(ir.ErrRateLimit, 429, "", "slow down")
	status, details := r323qbRenderDetails(t, e)
	if status != 429 {
		t.Fatalf("status=%d，想要 429", status)
	}
	if r323qbHasBadRequest(details) {
		t.Errorf("限流错误（无 Param）被伪造了空 BadRequest 明细：%+v", details)
	}
}

// 无 Param 的鉴权 / 上游不可用 / 内部错误同样不得伪造 BadRequest。
func TestR323QBNonParamErrorsNoBadRequest(t *testing.T) {
	cases := []struct {
		name string
		err  *ir.Error
	}{
		{"auth", ir.NewError(ir.ErrAuth, 401, "", "bad key")},
		{"unavailable", ir.NewError(ir.ErrUpstream, 503, "", "overloaded")},
		{"internal", ir.NewError(ir.ErrInternal, 500, "", "boom")},
		{"not_found", ir.NewError(ir.ErrNotFound, 404, "", "no model")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, details := r323qbRenderDetails(t, tc.err)
			if r323qbHasBadRequest(details) {
				t.Errorf("%s（无 Param）被伪造了空 BadRequest 明细：%+v", tc.name, details)
			}
		})
	}
}

// 对照 1：确有 Param 的 INVALID_ARGUMENT 仍须带 BadRequest + fieldViolations
//（合法明细不被误删，r229/r243 的 Param 往返契约保持）。
func TestR323QBControlParamKeepsBadRequest(t *testing.T) {
	e := ir.NewError(ir.ErrInvalidRequest, 400, "INVALID_ARGUMENT", "must be in [0,2]")
	e.Param = "generation_config.temperature"
	_, details := r323qbRenderDetails(t, e)
	if !r323qbHasBadRequest(details) {
		t.Fatalf("有 Param 的 INVALID_ARGUMENT 丢了合法的 BadRequest 明细：%+v", details)
	}
	for _, d := range details {
		if d.Type == r323qbBadRequestType {
			if len(d.FieldViolations) != 1 || d.FieldViolations[0].Field != "generation_config.temperature" {
				t.Errorf("BadRequest.fieldViolations 未保全 Param：%+v", d.FieldViolations)
			}
		}
	}
}

// 对照 2：带 RetryAfter 的限流仍须带 RetryInfo，且不再夹带空 BadRequest。
func TestR323QBControlRetryInfoKeptWithoutBadRequest(t *testing.T) {
	e := ir.NewError(ir.ErrRateLimit, 429, "", "quota exceeded")
	e.RetryAfter = time.Now().Add(30 * time.Second)
	_, details := r323qbRenderDetails(t, e)
	if r323qbHasBadRequest(details) {
		t.Errorf("带 RetryAfter 的限流被伪造了空 BadRequest：%+v", details)
	}
	found := false
	for _, d := range details {
		if d.Type == retryInfoType {
			found = true
		}
	}
	if !found {
		t.Errorf("合法的 RetryInfo 明细被误删：%+v", details)
	}
}
