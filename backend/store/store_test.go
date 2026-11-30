package store

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/aceaura/model-surge-transformer/backend/codec"
)

// 真实 PG 集成测试：TEST_PG_DSN 存在时运行（compose e2e 会注入）。
// 无 DSN 时跳过；跳过不算验证，e2e 必须真跑。
func testStore(t *testing.T) *Store {
	t.Helper()
	dsn := os.Getenv("TEST_PG_DSN")
	if dsn == "" {
		t.Skip("TEST_PG_DSN not set; real PG covered by compose e2e")
	}
	s, err := New(context.Background(), dsn, 50, 100*time.Millisecond)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	if err := s.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(s.Close)
	return s
}

func TestMigrateIdempotentAndDiagRoundtrip(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	d := codec.Diagnostic{
		Code: "dropped:cache_control", Severity: codec.SeverityLoss, Stage: codec.StageEncodeRequest,
		Path: "system", From: "anthropic", To: "chat_completions", Action: codec.ActionDropped,
		Reason: "dropped cache_control", ItemCount: 2,
	}
	s.EnqueueDiags("dryrun", []codec.Diagnostic{d})
	deadline := time.Now().Add(3 * time.Second)
	var agg []AggRow
	for time.Now().Before(deadline) {
		var err error
		agg, err = s.Aggregate(ctx, Filter{Code: "dropped:cache_control"})
		if err != nil {
			t.Fatalf("aggregate: %v", err)
		}
		if len(agg) > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(agg) == 0 || agg[0].Count == 0 || agg[0].ItemCount < 2 {
		t.Fatalf("aggregate missing: %+v", agg)
	}
	evs, err := s.Events(ctx, Filter{Code: "dropped:cache_control", Limit: 10})
	if err != nil || len(evs) == 0 {
		t.Fatalf("events: %v %d", err, len(evs))
	}
	if evs[0].Source != "dryrun" || evs[0].From != "anthropic" {
		t.Fatalf("event fields: %+v", evs[0])
	}
}

func TestDryRunAndMatrixRunPersistence(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	if err := s.SaveDryRun(ctx, DryRun{ID: fmt.Sprintf("dr-%d", time.Now().UnixNano()), Inbound: "anthropic", Outbound: "gemini", RequestBody: []byte(`{}`), Result: []byte(`{}`)}); err != nil {
		t.Fatalf("save dryrun: %v", err)
	}
	if err := s.SaveMatrixRun(ctx, MatrixRun{ID: fmt.Sprintf("mr-%d", time.Now().UnixNano()), Kind: "request", Passed: 12, Failed: 0, Skipped: 0, Detail: []byte(`[]`), DurationMs: 5}); err != nil {
		t.Fatalf("save run: %v", err)
	}
	runs, err := s.ListMatrixRuns(ctx, 10)
	if err != nil || len(runs) == 0 {
		t.Fatalf("list runs: %v %d", err, len(runs))
	}
	st, err := s.Stats(ctx)
	if err != nil || st.DryRuns == 0 || st.MatrixRuns == 0 {
		t.Fatalf("stats: %v %+v", err, st)
	}
}