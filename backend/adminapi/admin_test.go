package adminapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	transformer "github.com/aceaura/model-surge-transformer/backend"
	"github.com/aceaura/model-surge-transformer/backend/codec"
	"github.com/aceaura/model-surge-transformer/backend/config"
	"github.com/aceaura/model-surge-transformer/backend/store"
)

type fakeStore struct {
	mu     sync.Mutex
	diags  []codec.Diagnostic
	dry    []store.DryRun
	runs   []store.MatrixRun
	source string
}

func (f *fakeStore) EnqueueDiags(source string, d []codec.Diagnostic) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.source = source
	f.diags = append(f.diags, d...)
}
func (f *fakeStore) Aggregate(ctx context.Context, fl store.Filter) ([]store.AggRow, error) {
	return []store.AggRow{{Code: "dropped:cache_control", Count: 1}}, nil
}
func (f *fakeStore) Events(ctx context.Context, fl store.Filter) ([]store.EventRow, error) {
	return []store.EventRow{}, nil
}
func (f *fakeStore) SaveDryRun(ctx context.Context, d store.DryRun) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dry = append(f.dry, d)
	return nil
}
func (f *fakeStore) SaveMatrixRun(ctx context.Context, r store.MatrixRun) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs = append(f.runs, r)
	return nil
}
func (f *fakeStore) ListMatrixRuns(ctx context.Context, limit int) ([]store.MatrixRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.runs, nil
}
func (f *fakeStore) Stats(ctx context.Context) (store.Stats, error) {
	return store.Stats{Diagnostics: int64(len(f.diags))}, nil
}
func (f *fakeStore) Dropped() int64 { return 0 }

func setup(t *testing.T) (*httptest.Server, *fakeStore) {
	t.Helper()
	tr, _ := transformer.New()
	f := &fakeStore{}
	cfg := config.Config{AdminKey: "test-key", DryRunMaxBody: 1 << 20, MatrixTimeout: 30 * time.Second}
	srv := httptest.NewServer(New(tr, f, cfg).Routes())
	t.Cleanup(srv.Close)
	return srv, f
}

var testClient = http.DefaultClient

func do(t *testing.T, srv *httptest.Server, method, path, key string, body any) *http.Response {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req, _ := http.NewRequest(method, srv.URL+path, &buf)
	if key != "" {
		req.Header.Set("X-Admin-Key", key)
	}
	resp, err := testClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	return resp
}

func TestAuthMatrix(t *testing.T) {
	srv, _ := setup(t)
	if r := do(t, srv, "GET", "/healthz", "", nil); r.StatusCode != 200 {
		t.Fatalf("healthz must be open, got %d", r.StatusCode)
	}
	if r := do(t, srv, "GET", "/admin/protocols", "", nil); r.StatusCode != 401 {
		t.Fatalf("no key: want 401, got %d", r.StatusCode)
	}
	if r := do(t, srv, "GET", "/admin/protocols", "wrong", nil); r.StatusCode != 401 {
		t.Fatalf("wrong key: want 401, got %d", r.StatusCode)
	}
	if r := do(t, srv, "GET", "/admin/protocols", "test-key", nil); r.StatusCode != 200 {
		t.Fatalf("good key: want 200, got %d", r.StatusCode)
	}
	req, _ := http.NewRequest("GET", srv.URL+"/admin/protocols", nil)
	req.Header.Set("Authorization", "Bearer test-key")
	r, err := testClient.Do(req)
	if err != nil || r.StatusCode != 200 {
		t.Fatalf("bearer auth: %v %d", err, r.StatusCode)
	}
}

const dryBody = `{
  "inbound": "anthropic",
  "outbound": "chat_completions",
  "native_model": "gpt-test",
  "body": {"model":"claude-test","max_tokens":64,"system":[{"type":"text","text":"s","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":"hi"}]},
  "upstream_body": {"id":"chatcmpl-1","object":"chat.completion","model":"gpt-test","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}
}`

func TestDryRunPreviewAndZeroDial(t *testing.T) {
	srv, f := setup(t)
	// 证明 dry-run 不拨号：把默认 transport 换成必失败件，预览仍应成功。
	old := http.DefaultTransport
	testClient = &http.Client{Transport: old}
	defer func() { testClient = http.DefaultClient }()
	http.DefaultTransport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("dial forbidden in dry-run")
	})
	defer func() { http.DefaultTransport = old }()

	resp := do(t, srv, "POST", "/admin/dryrun", "test-key", json.RawMessage(dryBody))
	if resp.StatusCode != 200 {
		t.Fatalf("dryrun: want 200, got %d", resp.StatusCode)
	}
	var out struct {
		ID          string             `json:"id"`
		Wire        json.RawMessage    `json:"wire"`
		Diagnostics []codec.Diagnostic `json:"diagnostics"`
		Events      []json.RawMessage  `json:"events"`
		Aggregate   *struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"aggregate"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Events) == 0 || out.Aggregate == nil || len(out.Aggregate.Content) == 0 || out.Aggregate.Content[0].Text != "hello" {
		t.Fatalf("preview lacks events/aggregate: %+v", out)
	}
	if len(out.Diagnostics) == 0 {
		t.Fatal("cache_control loss must produce diagnostics")
	}
	if !strings.Contains(string(out.Wire), "gpt-test") {
		t.Fatal("wire lacks native model")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.source != "dryrun" || len(f.diags) == 0 || len(f.dry) != 1 {
		t.Fatalf("store not fed: source=%s diags=%d dry=%d", f.source, len(f.diags), len(f.dry))
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDryRunStrictRejected(t *testing.T) {
	srv, _ := setup(t)
	body := strings.Replace(dryBody, `"upstream_body"`, `"strict": true, "upstream_body"`, 1)
	resp := do(t, srv, "POST", "/admin/dryrun", "test-key", json.RawMessage(body))
	if resp.StatusCode != 400 {
		t.Fatalf("strict: want 400, got %d", resp.StatusCode)
	}
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if out["error"] != "strict_rejected" {
		t.Fatalf("want strict_rejected, got %v", out["error"])
	}
}

func TestDryRunTooLarge(t *testing.T) {
	tr, _ := transformer.New()
	f := &fakeStore{}
	cfg := config.Config{AdminKey: "k", DryRunMaxBody: 64, MatrixTimeout: time.Second}
	srv := httptest.NewServer(New(tr, f, cfg).Routes())
	defer srv.Close()
	resp := do(t, srv, "POST", "/admin/dryrun", "k", json.RawMessage(dryBody))
	if resp.StatusCode != 413 {
		t.Fatalf("oversize: want 413, got %d", resp.StatusCode)
	}
}

func TestMatrixRunAndHistory(t *testing.T) {
	srv, f := setup(t)
	resp := do(t, srv, "POST", "/admin/matrix/run", "test-key", map[string]string{"kind": "request"})
	if resp.StatusCode != 200 {
		t.Fatalf("matrix run: %d", resp.StatusCode)
	}
	var res struct {
		Passed int `json:"passed"`
		Failed int `json:"failed"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&res)
	if res.Passed == 0 || res.Failed != 0 {
		t.Fatalf("request matrix: passed=%d failed=%d", res.Passed, res.Failed)
	}
	if r := do(t, srv, "POST", "/admin/matrix/run", "test-key", map[string]string{"kind": "nope"}); r.StatusCode != 400 {
		t.Fatalf("unknown kind: want 400, got %d", r.StatusCode)
	}
	r := do(t, srv, "GET", "/admin/matrix/runs", "test-key", nil)
	var list struct {
		Runs []store.MatrixRun `json:"runs"`
	}
	_ = json.NewDecoder(r.Body).Decode(&list)
	if len(list.Runs) != 1 {
		t.Fatalf("history: %d runs", len(list.Runs))
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.runs) != 1 {
		t.Fatal("run not persisted")
	}
}

func TestDiagnosticsAndRuntime(t *testing.T) {
	srv, _ := setup(t)
	r := do(t, srv, "GET", "/admin/diagnostics?code=dropped:cache_control", "test-key", nil)
	if r.StatusCode != 200 {
		t.Fatalf("diagnostics: %d", r.StatusCode)
	}
	r = do(t, srv, "GET", "/admin/runtime", "test-key", nil)
	var rt map[string]any
	_ = json.NewDecoder(r.Body).Decode(&rt)
	if rt["version"] != Version {
		t.Fatalf("runtime version: %v", rt["version"])
	}
}