// Package adminapi 管理/诊断面：admin key 鉴权、dry-run 转换预览、
// 诊断聚合查询、矩阵运行与 runtime。不执行任何上游 HTTP。
package adminapi

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	transformer "github.com/aceaura/model-surge-transformer/backend"
	"github.com/aceaura/model-surge-transformer/backend/apperr"
	"github.com/aceaura/model-surge-transformer/backend/bridge"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/config"
	"github.com/aceaura/model-surge-transformer/backend/internal/testmatrix"
	"github.com/aceaura/model-surge-transformer/backend/ir"
	"github.com/aceaura/model-surge-transformer/backend/store"
)

// Version 服务版本，runtime 展示。
const Version = "0.1.0"

// Store 管理面需要的窄持久化接口（便于 httptest 假件）。
type Store interface {
	EnqueueDiags(source string, d []codec.Diagnostic)
	Aggregate(ctx context.Context, f store.Filter) ([]store.AggRow, error)
	Events(ctx context.Context, f store.Filter) ([]store.EventRow, error)
	SaveDryRun(ctx context.Context, d store.DryRun) error
	SaveMatrixRun(ctx context.Context, r store.MatrixRun) error
	ListMatrixRuns(ctx context.Context, limit int) ([]store.MatrixRun, error)
	Stats(ctx context.Context) (store.Stats, error)
	Dropped() int64
}

// Handler 管理面路由。
type Handler struct {
	tr      *transformer.Transformer
	st      Store
	cfg     config.Config
	started time.Time
}

// New 建管理面。
func New(tr *transformer.Transformer, st Store, cfg config.Config) *Handler {
	return &Handler{tr: tr, st: st, cfg: cfg, started: time.Now()}
}

// Routes 装配 mux；/healthz 无鉴权，其余 admin key。
func (h *Handler) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", h.healthz)
	mux.HandleFunc("GET /admin/protocols", h.auth(h.protocols))
	mux.HandleFunc("POST /admin/dryrun", h.auth(h.dryrun))
	mux.HandleFunc("GET /admin/diagnostics", h.auth(h.diagnostics))
	mux.HandleFunc("GET /admin/diagnostics/events", h.auth(h.diagnosticEvents))
	mux.HandleFunc("POST /admin/matrix/run", h.auth(h.matrixRun))
	mux.HandleFunc("GET /admin/matrix/runs", h.auth(h.matrixRuns))
	mux.HandleFunc("GET /admin/runtime", h.auth(h.runtime))
	return mux
}

func (h *Handler) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("X-Admin-Key")
		if key == "" {
			auth := r.Header.Get("Authorization")
			key = strings.TrimPrefix(auth, "Bearer ")
		}
		if subtle.ConstantTimeCompare([]byte(key), []byte(h.cfg.AdminKey)) != 1 {
			apperr.Write(w, apperr.New(http.StatusUnauthorized, "unauthorized", "missing or invalid admin key"))
			return
		}
		next(w, r)
	}
}

func rid() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (h *Handler) healthz(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]string{"status": "ok"})
}

func (h *Handler) protocols(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{"protocols": h.tr.Protocols()})
}

type dryRunRequest struct {
	Inbound      string          `json:"inbound"`
	Body         json.RawMessage `json:"body"`
	Outbound     string          `json:"outbound"`
	NativeModel  string          `json:"native_model"`
	Strict       bool            `json:"strict"`
	Defaults     json.RawMessage `json:"defaults,omitempty"`
	Overrides    json.RawMessage `json:"overrides,omitempty"`
	UpstreamBody json.RawMessage `json:"upstream_body,omitempty"`
	UpstreamSSE  string          `json:"upstream_sse,omitempty"`
}

type dryRunResponse struct {
	ID          string             `json:"id"`
	IR          *ir.Request        `json:"ir"`
	Wire        json.RawMessage    `json:"wire"`
	Diagnostics []codec.Diagnostic `json:"diagnostics"`
	Events      []ir.Event         `json:"events,omitempty"`
	Aggregate   *ir.Response       `json:"aggregate,omitempty"`
}

func (h *Handler) dryrun(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, int64(h.cfg.DryRunMaxBody))
	var req dryRunRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apperr.Write(w, apperr.New(http.StatusRequestEntityTooLarge, "body_too_large_or_invalid", err.Error()))
		return
	}
	if req.Inbound == "" || req.Outbound == "" || len(req.Body) == 0 {
		apperr.Write(w, apperr.New(http.StatusBadRequest, "invalid_input", "inbound, outbound and body are required"))
		return
	}
	tr, _ := transformer.New(transformer.WithStrict(req.Strict))
	dec, err := tr.DecodeRequest(req.Inbound, req.Body)
	if err != nil {
		apperr.Write(w, apperr.New(http.StatusBadRequest, "decode_failed", err.Error()))
		return
	}
	enc, err := tr.EncodeRequestFrom(req.Inbound, dec.Request, transformer.Target{
		Protocol:    req.Outbound,
		NativeModel: req.NativeModel,
		Defaults:    req.Defaults,
		Overrides:   req.Overrides,
	})
	if err != nil {
		if use, ok := err.(*transformer.UnsupportedSemanticError); ok {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "strict_rejected", "diagnostics": use.Diagnostics})
			return
		}
		apperr.Write(w, apperr.New(http.StatusBadRequest, "encode_failed", err.Error()))
		return
	}
	diags := append([]codec.Diagnostic{}, dec.Diagnostics...)
	diags = append(diags, enc.Diagnostics...)

	resp := dryRunResponse{ID: rid(), IR: dec.Request, Wire: enc.Body, Diagnostics: diags}
	oc, ok := tr.Outbound(req.Outbound)
	if !ok {
		apperr.Write(w, apperr.New(http.StatusBadRequest, "unknown_outbound", req.Outbound))
		return
	}
	switch {
	case req.UpstreamSSE != "":
		var a bridge.Aggregate
		s := bridge.New(oc.NewStreamDecoder(), nil)
		sc := codec.NewFrameScanner(strings.NewReader(req.UpstreamSSE))
		for sc.Scan() {
			f := sc.Frame()
			evs, err := s.Events(f.Event, f.Data)
			if err != nil {
				apperr.Write(w, apperr.New(http.StatusBadRequest, "upstream_sse_invalid", err.Error()))
				return
			}
			resp.Events = append(resp.Events, evs...)
			a.AddAll(evs)
		}
		if err := sc.Err(); err != nil {
			apperr.Write(w, apperr.New(http.StatusBadRequest, "upstream_sse_invalid", err.Error()))
			return
		}
		tail := s.FinishEvents()
		resp.Events = append(resp.Events, tail...)
		a.AddAll(tail)
		if ov := a.Overflow(); ov != "" {
			apperr.Write(w, apperr.New(http.StatusRequestEntityTooLarge, "aggregate_overflow", ov))
			return
		}
		resp.Aggregate = a.Response()
	case len(req.UpstreamBody) > 0:
		var notes []string
		var ur *ir.Response
		if ld, ok := oc.(codec.LossyResponseDecoder); ok {
			ur, notes, err = ld.DecodeResponseLossy(req.UpstreamBody)
		} else {
			ur, err = oc.DecodeResponse(req.UpstreamBody)
		}
		if err != nil {
			apperr.Write(w, apperr.New(http.StatusBadRequest, "upstream_body_invalid", err.Error()))
			return
		}
		diags = append(diags, codec.DiagnosticsFromNotes(notes, req.Outbound, req.Inbound, codec.StageDecodeResponse)...)
		resp.Diagnostics = diags
		resp.Events = bridge.ResponseEvents(ur)
		resp.Aggregate = bridge.AggregateResponse(ur)
	}

	h.st.EnqueueDiags("dryrun", diags)
	resultJSON, _ := json.Marshal(resp)
	if err := h.st.SaveDryRun(r.Context(), store.DryRun{
		ID: resp.ID, Inbound: req.Inbound, Outbound: req.Outbound, Strict: req.Strict,
		RequestBody: req.Body, Result: resultJSON,
	}); err != nil {
		// 落库失败不阻塞预览响应：诊断与预览仍返回，错误进 runtime 观测。
		_ = err
	}
	writeJSON(w, resp)
}

func parseFilter(r *http.Request) store.Filter {
	q := r.URL.Query()
	f := store.Filter{
		Code:   q.Get("code"),
		From:   q.Get("from"),
		To:     q.Get("to"),
		Action: q.Get("action"),
	}
	if v := q.Get("since"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			f.Since = t
		}
	}
	if v := q.Get("limit"); v != "" {
		fmt.Sscanf(v, "%d", &f.Limit)
	}
	if v := q.Get("offset"); v != "" {
		fmt.Sscanf(v, "%d", &f.Offset)
	}
	return f
}

func (h *Handler) diagnostics(w http.ResponseWriter, r *http.Request) {
	rows, err := h.st.Aggregate(r.Context(), parseFilter(r))
	if err != nil {
		apperr.Write(w, apperr.New(http.StatusInternalServerError, "store_error", err.Error()))
		return
	}
	writeJSON(w, map[string]any{"aggregate": rows})
}

func (h *Handler) diagnosticEvents(w http.ResponseWriter, r *http.Request) {
	rows, err := h.st.Events(r.Context(), parseFilter(r))
	if err != nil {
		apperr.Write(w, apperr.New(http.StatusInternalServerError, "store_error", err.Error()))
		return
	}
	writeJSON(w, map[string]any{"events": rows})
}

func (h *Handler) matrixRun(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind string `json:"kind"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apperr.Write(w, apperr.New(http.StatusBadRequest, "invalid_input", err.Error()))
		return
	}
	valid := false
	for _, k := range testmatrix.Kinds() {
		if k == req.Kind {
			valid = true
		}
	}
	if !valid {
		apperr.Write(w, apperr.New(http.StatusBadRequest, "unknown_kind", req.Kind))
		return
	}
	res := testmatrix.Run(req.Kind, h.cfg.MatrixTimeout)
	detail, _ := json.Marshal(res.Detail)
	if err := h.st.SaveMatrixRun(r.Context(), store.MatrixRun{
		ID: rid(), Kind: res.Kind, Passed: res.Passed, Failed: res.Failed, Skipped: res.Skipped,
		Detail: detail, DurationMs: res.DurationMs,
	}); err != nil {
		apperr.Write(w, apperr.New(http.StatusInternalServerError, "store_error", err.Error()))
		return
	}
	writeJSON(w, res)
}

func (h *Handler) matrixRuns(w http.ResponseWriter, r *http.Request) {
	runs, err := h.st.ListMatrixRuns(r.Context(), 50)
	if err != nil {
		apperr.Write(w, apperr.New(http.StatusInternalServerError, "store_error", err.Error()))
		return
	}
	writeJSON(w, map[string]any{"runs": runs})
}

func (h *Handler) runtime(w http.ResponseWriter, r *http.Request) {
	st, err := h.st.Stats(r.Context())
	if err != nil {
		apperr.Write(w, apperr.New(http.StatusInternalServerError, "store_error", err.Error()))
		return
	}
	writeJSON(w, map[string]any{
		"version":        Version,
		"uptime_seconds": int(time.Since(h.started).Seconds()),
		"stats":          st,
		"dropped_diags":  h.st.Dropped(),
		"kinds":          testmatrix.Kinds(),
	})
}