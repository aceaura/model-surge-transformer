// Package store 管理/诊断面持久化：pgx/v5 + PostgreSQL，schema.sql 在
// advisory lock 下单事务迁移（镜像 relay store.migrate 形态）。
package store

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aceaura/model-surge-transformer/backend/codec"
)

//go:embed schema.sql
var schemaSQL string

// schemaLock 与 relay 同约定：事务级 advisory lock 串行化迁移。
const schemaLock int64 = 8675309

// Store PG 持久化与诊断异步批量写入。
type Store struct {
	pool *pgxpool.Pool

	mu      sync.Mutex
	pending []pendingDiag
	dropped atomic.Int64
	wake    chan struct{}
	done    chan struct{}
	batch   int
	every   time.Duration
}

type pendingDiag struct {
	source string
	d      codec.Diagnostic
}

// New 建连接池并启动诊断 flusher。batch/every 为批量阈值与flush间隔。
func New(ctx context.Context, dsn string, batch int, every time.Duration) (*Store, error) {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("store: pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("store: ping: %w", err)
	}
	s := &Store{
		pool:  pool,
		wake:  make(chan struct{}, 1),
		done:  make(chan struct{}),
		batch: batch,
		every: every,
	}
	go s.flushLoop()
	return s, nil
}

// Migrate 单事务 + advisory lock 执行 schema.sql。
func (s *Store) Migrate(ctx context.Context) error {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("store: begin: %w", err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, schemaLock); err != nil {
		return fmt.Errorf("store: advisory lock: %w", err)
	}
	if _, err := tx.Exec(ctx, schemaSQL); err != nil {
		return fmt.Errorf("store: schema: %w", err)
	}
	return tx.Commit(ctx)
}

// Close 停 flusher 并冲刷残余诊断，再关池。
func (s *Store) Close() {
	close(s.done)
	s.flush(context.Background())
	s.pool.Close()
}

// Dropped 返回因队列满被丢弃的诊断条数（观测可见，不静默）。
func (s *Store) Dropped() int64 { return s.dropped.Load() }

// EnqueueDiags 非阻塞入队；队列满计丢弃，不阻塞请求路径。
func (s *Store) EnqueueDiags(source string, diags []codec.Diagnostic) {
	if len(diags) == 0 {
		return
	}
	s.mu.Lock()
	if len(s.pending)+len(diags) > 10000 {
		s.dropped.Add(int64(len(diags)))
		s.mu.Unlock()
		return
	}
	for _, d := range diags {
		s.pending = append(s.pending, pendingDiag{source: source, d: d})
	}
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Store) flushLoop() {
	t := time.NewTicker(s.every)
	defer t.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-s.wake:
			s.flush(context.Background())
		case <-t.C:
			s.flush(context.Background())
		}
	}
}

func (s *Store) flush(ctx context.Context) {
	s.mu.Lock()
	batch := s.pending
	s.pending = nil
	s.mu.Unlock()
	if len(batch) == 0 {
		return
	}
	rows := make([][]any, 0, len(batch))
	for _, p := range batch {
		rows = append(rows, []any{
			p.source, p.d.Code, string(p.d.Severity), string(p.d.Stage), p.d.Path,
			p.d.From, p.d.To, string(p.d.Action), p.d.Reason, p.d.ItemCount,
		})
	}
	_, err := s.pool.CopyFrom(ctx, pgx.Identifier{"diagnostic_events"},
		[]string{"source", "code", "severity", "stage", "path", "from_proto", "to_proto", "action", "reason", "item_count"},
		pgx.CopyFromRows(rows))
	if err != nil {
		// 写失败降级为丢弃计数：不阻塞管理面响应，runtime 可见。
		s.dropped.Add(int64(len(batch)))
	}
}

// Filter 诊断查询过滤。
type Filter struct {
	Code   string
	From   string
	To     string
	Action string
	Since  time.Time
	Limit  int
	Offset int
}

// AggRow 按稳定 Code 聚合行。
type AggRow struct {
	Code      string `json:"code"`
	Severity  string `json:"severity"`
	Action    string `json:"action"`
	From      string `json:"from"`
	To        string `json:"to"`
	Count     int64  `json:"count"`
	ItemCount int64  `json:"item_count"`
}

// EventRow 诊断明细行。
type EventRow struct {
	ID        int64     `json:"id"`
	Source    string    `json:"source"`
	Code      string    `json:"code"`
	Severity  string    `json:"severity"`
	Stage     string    `json:"stage"`
	Path      string    `json:"path"`
	From      string    `json:"from"`
	To        string    `json:"to"`
	Action    string    `json:"action"`
	Reason    string    `json:"reason"`
	ItemCount int       `json:"item_count"`
	CreatedAt time.Time `json:"created_at"`
}

func where(f Filter) (string, []any) {
	clause := " WHERE TRUE"
	args := []any{}
	add := func(col, val string) {
		if val != "" {
			args = append(args, val)
			clause += fmt.Sprintf(" AND %s = $%d", col, len(args))
		}
	}
	add("code", f.Code)
	add("from_proto", f.From)
	add("to_proto", f.To)
	add("action", f.Action)
	if !f.Since.IsZero() {
		args = append(args, f.Since)
		clause += fmt.Sprintf(" AND created_at >= $%d", len(args))
	}
	return clause, args
}

// Aggregate 按 Code+From+To+Action 聚合计数。
func (s *Store) Aggregate(ctx context.Context, f Filter) ([]AggRow, error) {
	w, args := where(f)
	q := `SELECT code, severity, action, from_proto, to_proto, COUNT(*), COALESCE(SUM(item_count),0)
	      FROM diagnostic_events` + w + ` GROUP BY code, severity, action, from_proto, to_proto ORDER BY COUNT(*) DESC`
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AggRow{}
	for rows.Next() {
		var r AggRow
		if err := rows.Scan(&r.Code, &r.Severity, &r.Action, &r.From, &r.To, &r.Count, &r.ItemCount); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Events 明细分页。
func (s *Store) Events(ctx context.Context, f Filter) ([]EventRow, error) {
	w, args := where(f)
	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	args = append(args, limit, f.Offset)
	q := `SELECT id, source, code, severity, stage, path, from_proto, to_proto, action, reason, item_count, created_at
	      FROM diagnostic_events` + w + fmt.Sprintf(" ORDER BY id DESC LIMIT $%d OFFSET $%d", len(args)-1, len(args))
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EventRow{}
	for rows.Next() {
		var r EventRow
		if err := rows.Scan(&r.ID, &r.Source, &r.Code, &r.Severity, &r.Stage, &r.Path, &r.From, &r.To, &r.Action, &r.Reason, &r.ItemCount, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DryRun 预览记录。
type DryRun struct {
	ID          string          `json:"id"`
	Inbound     string          `json:"inbound"`
	Outbound    string          `json:"outbound"`
	Strict      bool            `json:"strict"`
	RequestBody json.RawMessage `json:"request_body"`
	Result      json.RawMessage `json:"result"`
	CreatedAt   time.Time       `json:"created_at"`
}

// SaveDryRun 落预览记录。
func (s *Store) SaveDryRun(ctx context.Context, d DryRun) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO dry_runs (id, inbound, outbound, strict, request_body, result) VALUES ($1,$2,$3,$4,$5,$6)`,
		d.ID, d.Inbound, d.Outbound, d.Strict, d.RequestBody, d.Result)
	return err
}

// MatrixRun 矩阵运行记录。
type MatrixRun struct {
	ID         string          `json:"id"`
	Kind       string          `json:"kind"`
	Passed     int             `json:"passed"`
	Failed     int             `json:"failed"`
	Skipped    int             `json:"skipped"`
	Detail     json.RawMessage `json:"detail"`
	DurationMs int             `json:"duration_ms"`
	CreatedAt  time.Time       `json:"created_at"`
}

// SaveMatrixRun 落运行结果。
func (s *Store) SaveMatrixRun(ctx context.Context, r MatrixRun) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO matrix_runs (id, kind, passed, failed, skipped, detail, duration_ms) VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		r.ID, r.Kind, r.Passed, r.Failed, r.Skipped, r.Detail, r.DurationMs)
	return err
}

// ListMatrixRuns 历史倒序。
func (s *Store) ListMatrixRuns(ctx context.Context, limit int) ([]MatrixRun, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id, kind, passed, failed, skipped, detail, duration_ms, created_at FROM matrix_runs ORDER BY created_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MatrixRun{}
	for rows.Next() {
		var r MatrixRun
		if err := rows.Scan(&r.ID, &r.Kind, &r.Passed, &r.Failed, &r.Skipped, &r.Detail, &r.DurationMs, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Stats runtime 计数。
type Stats struct {
	Diagnostics int64 `json:"diagnostics"`
	DryRuns     int64 `json:"dry_runs"`
	MatrixRuns  int64 `json:"matrix_runs"`
}

// Stats 三表计数。
func (s *Store) Stats(ctx context.Context) (Stats, error) {
	var st Stats
	err := s.pool.QueryRow(ctx,
		`SELECT (SELECT COUNT(*) FROM diagnostic_events), (SELECT COUNT(*) FROM dry_runs), (SELECT COUNT(*) FROM matrix_runs)`).
		Scan(&st.Diagnostics, &st.DryRuns, &st.MatrixRuns)
	return st, err
}